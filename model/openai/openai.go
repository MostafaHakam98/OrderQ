// Package openai implements api.Model with any OpenAI-compatible chat
// completions server: a self-hosted model behind vLLM, llama.cpp, Ollama or
// LM Studio, or a hosted API. It asks the same thing as the Gemini adapter
// (same prompts, same response schemas), so models can be compared.
//
// Many self-hosted servers (and proxies in front of them) ignore
// response_format, so the JSON Schema is written into the system prompt and
// the answer is parsed strictly: anything that isn't one JSON object of the
// right shape is sent back once to be fixed.
package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"orderbot/api"
	"orderbot/model/gemini"
)

// DefaultRetries is used by New: 1 try + 3 retries = 4 attempts.
const DefaultRetries = 3

// Client calls POST {BaseURL}/chat/completions.
type Client struct {
	BaseURL string // e.g. http://host:8000/v1 (without /chat/completions)
	Model   string
	Key     string // sent as a Bearer token when set
	// Thinking lets reasoning models (Qwen 3 and the like) think before
	// answering. Off by default: this is extraction, and thinking makes each
	// message take many seconds.
	Thinking bool
	HTTP     *http.Client
	// Retries is how many times a call is retried when the server is busy
	// (429, 5xx) or can't be reached. Backoff is the wait before each retry.
	Retries int
	Backoff []time.Duration
	Log     *slog.Logger
}

// New returns a client for an OpenAI-compatible server.
func New(baseURL, model, key string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, Key: key,
		HTTP: &http.Client{Timeout: 3 * time.Minute}, Retries: DefaultRetries,
		Backoff: []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}, Log: slog.Default()}
}

// Interpret reads one chat message.
func (c *Client) Interpret(ctx context.Context, x api.Context) (api.Interpretation, error) {
	var out api.Interpretation
	input, err := json.Marshal(x)
	if err != nil {
		return out, err
	}
	err = c.generate(ctx, system(gemini.InterpretPrompt(), gemini.InterpretSchema()), []part{{Type: "text", Text: string(input)}}, &out)
	return out, err
}

// ReadReceipt reads a receipt photo and matches it to the order lines.
func (c *Client) ReadReceipt(ctx context.Context, x api.ReceiptContext, image []byte, mime string) (api.Receipt, error) {
	var out api.Receipt
	input, err := json.Marshal(x)
	if err != nil {
		return out, err
	}
	parts := []part{
		{Type: "image_url", ImageURL: &imageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(image)}},
		{Type: "text", Text: string(input)},
	}
	err = c.generate(ctx, system(gemini.ReceiptPrompt(), gemini.ReceiptSchema()), parts, &out)
	return out, err
}

// system is the task prompt plus the answer's JSON Schema.
func system(prompt string, schema map[string]any) string {
	s, _ := json.MarshalIndent(jsonSchema(schema), "", " ")
	return prompt + "\n\nAnswer with exactly one JSON object and nothing else (no prose, no code fences). " +
		"It must match this JSON Schema; include every property:\n" + string(s)
}

// jsonSchema turns Gemini's OpenAPI-style schema into standard JSON Schema:
// lower-case types, no propertyOrdering.
func jsonSchema(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range t {
			switch {
			case k == "propertyOrdering":
			case k == "type":
				if s, ok := x.(string); ok {
					out[k] = strings.ToLower(s)
				}
			default:
				out[k] = jsonSchema(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = jsonSchema(x)
		}
		return out
	}
	return v
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string, or []part for the user
}

type part struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type request struct {
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	MaxTokens   int       `json:"max_tokens"`
	Temperature float64   `json:"temperature"`
	// chat_template_kwargs switches thinking on or off on vLLM and SGLang
	// (Qwen 3 and similar); other servers ignore it.
	TemplateArgs map[string]any `json:"chat_template_kwargs,omitempty"`
}

type response struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error  any `json:"error"`
	Detail any `json:"detail"`
}

// retryable marks errors worth another try: the server is busy or down.
type retryable struct{ error }

// generate asks for one JSON answer and decodes it into out. A reply that
// isn't valid JSON of that shape is sent back once to be fixed.
func (c *Client) generate(ctx context.Context, system string, user []part, out any) error {
	msgs := []message{{Role: "system", Content: system}, {Role: "user", Content: user}}
	text, err := c.complete(ctx, msgs)
	if err != nil {
		return err
	}
	perr := decode(text, out)
	if perr == nil {
		return nil
	}
	if c.Log != nil {
		c.Log.Warn("model answer wasn't valid JSON, asking again", "err", perr)
	}
	msgs = append(msgs, message{Role: "assistant", Content: text},
		message{Role: "user", Content: "That wasn't a valid answer (" + perr.Error() + "). Reply with only the JSON object."})
	if text, err = c.complete(ctx, msgs); err != nil {
		return err
	}
	if err := decode(text, out); err != nil {
		return fmt.Errorf("model answer isn't valid JSON: %w", err)
	}
	return nil
}

var thinkRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

// decode reads the JSON object in a model's reply, tolerating thinking tags
// and code fences around it.
func decode(text string, out any) error {
	text = thinkRe.ReplaceAllString(text, "")
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return errors.New("no JSON object in the reply")
	}
	return json.Unmarshal([]byte(text[start:end+1]), out)
}

// complete sends msgs, retrying while the server is busy, and returns the reply text.
func (c *Client) complete(ctx context.Context, msgs []message) (string, error) {
	for attempt := 0; ; attempt++ {
		text, err := c.completeOnce(ctx, msgs)
		var r retryable
		if err == nil || !errors.As(err, &r) || attempt >= c.Retries {
			if r.error != nil {
				return "", r.error
			}
			return text, err
		}
		wait := 5 * time.Second
		if len(c.Backoff) > 0 {
			wait = c.Backoff[min(attempt, len(c.Backoff)-1)]
		}
		if c.Log != nil {
			c.Log.Warn("model busy, retrying", "attempt", fmt.Sprintf("%d/%d", attempt+2, c.Retries+1), "wait", wait, "err", r.error)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *Client) completeOnce(ctx context.Context, msgs []message) (string, error) {
	body, err := json.Marshal(request{Model: c.Model, Messages: msgs, MaxTokens: 8192,
		TemplateArgs: map[string]any{"enable_thinking": c.Thinking}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", retryable{fmt.Errorf("model: %w", err)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", retryable{fmt.Errorf("model: reading reply: %w", err)}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", retryable{fmt.Errorf("model: %s: %s", resp.Status, snippet(raw))}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("model: %s: %s", resp.Status, snippet(raw))
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", fmt.Errorf("model: unreadable reply: %w", err)
	}
	if len(r.Choices) == 0 {
		return "", fmt.Errorf("model: no answer: %s", snippet(raw))
	}
	if r.Choices[0].FinishReason == "length" {
		return "", errors.New("model: answer cut off (max_tokens)")
	}
	return r.Choices[0].Message.Content, nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
