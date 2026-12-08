// Package openai implements api.Model with any OpenAI-compatible chat
// completions server: a self-hosted model behind vLLM, llama.cpp, Ollama or
// LM Studio. It asks the same thing as the Gemini adapter
// (model/llm), so models can be compared.
//
// Many self-hosted servers (and proxies in front of them) ignore
// response_format, so the JSON Schema is written into the system prompt and
// the answer is parsed strictly: anything that isn't one JSON object of the
// right shape is sent back once to be fixed. Servers that enforce a schema
// also get it as response_format (Client.JSONSchema).
package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"orderbot/api"
	"orderbot/model/llm"
)

// Client calls POST {BaseURL}/chat/completions.
type Client struct {
	BaseURL string // e.g. http://host:8000/v1 (without /chat/completions)
	Model   string
	Key     string // sent as a Bearer token when set
	// Thinking lets reasoning models (Qwen 3 and the like) think before
	// answering. Off by default: this is extraction, and thinking makes each
	// message take many seconds.
	Thinking bool
	// JSONSchema also sends the answer's schema as response_format, for
	// servers that make the model follow it.
	JSONSchema bool
	HTTP       *http.Client
	// Retry retries when the server is busy (429, 5xx) or can't be reached.
	llm.Retry
}

// New returns a client for an OpenAI-compatible server.
func New(baseURL, model, key string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, Key: key,
		HTTP: &http.Client{Timeout: 3 * time.Minute}, Retry: llm.DefaultRetry()}
}

// Interpret reads one chat message.
func (c *Client) Interpret(ctx context.Context, x api.Context) (api.Interpretation, error) {
	var out api.Interpretation
	input, err := json.Marshal(x)
	if err != nil {
		return out, err
	}
	err = c.generate(ctx, "interpretation", llm.InterpretPrompt, llm.InterpretSchema(), []part{{Type: "text", Text: string(input)}}, &out)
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
	err = c.generate(ctx, "receipt", llm.ReceiptPrompt, llm.ReceiptSchema(), parts, &out)
	return out, err
}

// system is the task prompt plus the answer's JSON Schema.
func system(prompt string, schema any) string {
	s, _ := json.MarshalIndent(schema, "", " ")
	return prompt + "\n\nAnswer with exactly one JSON object and nothing else (no prose, no code fences). " +
		"It must match this JSON Schema; include every property:\n" + string(s)
}

// jsonSchema turns Gemini's OpenAPI-style schema into standard JSON Schema:
// lower-case types, and properties in propertyOrdering's order (else
// required's) instead of a propertyOrdering list. A model held to the schema
// writes properties in that order, so it matters: receipt items come before
// the candidates that refer to them.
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
			case k == "properties":
				props, _ := x.(map[string]any)
				order, _ := t["propertyOrdering"].([]string)
				if order == nil {
					order, _ = t["required"].([]string)
				}
				out[k] = inOrder(props, order)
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

// object is a JSON object that keeps its keys in order.
type object []field

type field struct {
	key   string
	value any
}

// inOrder is props as an object in order, then any props order leaves out
// (sorted), each converted by jsonSchema.
func inOrder(props map[string]any, order []string) object {
	var out object
	for _, k := range order {
		if x, ok := props[k]; ok {
			out = append(out, field{k, jsonSchema(x)})
		}
	}
	rest := slices.Sorted(maps.Keys(props))
	for _, k := range rest {
		if !slices.Contains(order, k) {
			out = append(out, field{k, jsonSchema(props[k])})
		}
	}
	return out
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(f.key)
		v, err := json.Marshal(f.value)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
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
	TemplateArgs   map[string]any  `json:"chat_template_kwargs,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type responseFormat struct {
	Type       string      `json:"type"` // json_schema
	JSONSchema namedSchema `json:"json_schema"`
}

type namedSchema struct {
	Name   string `json:"name"`
	Strict bool   `json:"strict"`
	Schema any    `json:"schema"`
}

type response struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// generate asks for one JSON answer (named name, for response_format) and
// decodes it into out. A reply that isn't valid JSON of that shape is sent
// back once to be fixed.
func (c *Client) generate(ctx context.Context, name, prompt string, schema map[string]any, user []part, out any) error {
	js := jsonSchema(schema)
	var format *responseFormat
	if c.JSONSchema {
		format = &responseFormat{Type: "json_schema", JSONSchema: namedSchema{Name: name, Strict: true, Schema: js}}
	}
	msgs := []message{{Role: "system", Content: system(prompt, js)}, {Role: "user", Content: user}}
	text, err := c.complete(ctx, msgs, format)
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
	if text, err = c.complete(ctx, msgs, format); err != nil {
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
func (c *Client) complete(ctx context.Context, msgs []message, format *responseFormat) (text string, err error) {
	err = c.Do(ctx, func() error {
		text, err = c.completeOnce(ctx, msgs, format)
		return err
	})
	return text, err
}

func (c *Client) completeOnce(ctx context.Context, msgs []message, format *responseFormat) (string, error) {
	body, err := json.Marshal(request{Model: c.Model, Messages: msgs, MaxTokens: 8192,
		TemplateArgs: map[string]any{"enable_thinking": c.Thinking}, ResponseFormat: format})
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
		return "", llm.SendFailed(ctx, fmt.Errorf("model: %w", err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", llm.Busy{Err: fmt.Errorf("model: reading reply: %w", err)}
	}
	if llm.BusyStatus(resp.StatusCode) {
		return "", llm.Busy{Err: fmt.Errorf("model: %s: %s", resp.Status, snippet(raw))}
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
