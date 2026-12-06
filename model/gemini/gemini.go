// Package gemini implements api.Model with Google's Gemini API over plain HTTP.
package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"orderbot/api"
	"orderbot/model/llm"
)

// DefaultModel always points at Google's current Flash model.
const DefaultModel = "gemini-flash-latest"

// DefaultThinking keeps Gemini 3 models fast; this task is extraction, not reasoning.
const DefaultThinking = "minimal"

// Gemini calls the Gemini generateContent endpoint.
type Gemini struct {
	Key      string
	Model    string
	Thinking string // Gemini 3 thinkingLevel (minimal, low, medium, high); "off" = don't send
	BaseURL  string // default https://generativelanguage.googleapis.com
	HTTP     *http.Client
	// Retry retries when the model is unavailable (503), rate limited (429),
	// has a server error, or the connection fails.
	llm.Retry
}

// New returns a Gemini client.
func New(key, model, thinking string) *Gemini {
	if model == "" {
		model = DefaultModel
	}
	if thinking == "" {
		thinking = DefaultThinking
	}
	return &Gemini{Key: key, Model: model, Thinking: thinking, BaseURL: "https://generativelanguage.googleapis.com",
		HTTP: &http.Client{Timeout: 60 * time.Second}, Retry: llm.DefaultRetry()}
}

type request struct {
	SystemInstruction content          `json:"systemInstruction"`
	Contents          []content        `json:"contents"`
	GenerationConfig  generationConfig `json:"generationConfig"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type part struct {
	Text       string      `json:"text,omitempty"`
	Thought    bool        `json:"thought,omitempty"`
	InlineData *inlineData `json:"inlineData,omitempty"`
}

type inlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type generationConfig struct {
	ResponseMimeType string          `json:"responseMimeType"`
	ResponseSchema   map[string]any  `json:"responseSchema"`
	ThinkingConfig   *thinkingConfig `json:"thinkingConfig,omitempty"`
}

type thinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel"`
}

type response struct {
	Candidates []struct {
		Content      content `json:"content"`
		FinishReason string  `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// Interpret sends the context to Gemini and parses its JSON answer.
func (g *Gemini) Interpret(ctx context.Context, c api.Context) (api.Interpretation, error) {
	var out api.Interpretation
	input, err := json.Marshal(c)
	if err != nil {
		return out, err
	}
	err = g.generate(ctx, g.Thinking, llm.InterpretPrompt, []part{{Text: string(input)}}, llm.InterpretSchema(), &out)
	return out, err
}

// ReadReceipt reads a receipt photo and matches it to the order lines.
// Matching needs more care than parsing, so it thinks at least "low".
func (g *Gemini) ReadReceipt(ctx context.Context, c api.ReceiptContext, image []byte, mime string) (api.Receipt, error) {
	var out api.Receipt
	input, err := json.Marshal(c)
	if err != nil {
		return out, err
	}
	thinking := g.Thinking
	if thinking == "minimal" {
		thinking = "low"
	}
	parts := []part{
		{InlineData: &inlineData{MimeType: mime, Data: base64.StdEncoding.EncodeToString(image)}},
		{Text: string(input)},
	}
	err = g.generate(ctx, thinking, llm.ReceiptPrompt, parts, llm.ReceiptSchema(), &out)
	return out, err
}

func (g *Gemini) generate(ctx context.Context, thinking, system string, parts []part, schema map[string]any, out any) error {
	return g.Do(ctx, func() error { return g.generateOnce(ctx, thinking, system, parts, schema, out) })
}

func (g *Gemini) generateOnce(ctx context.Context, thinking, system string, parts []part, schema map[string]any, out any) error {
	gc := generationConfig{ResponseMimeType: "application/json", ResponseSchema: schema}
	if thinking != "" && thinking != "off" {
		gc.ThinkingConfig = &thinkingConfig{ThinkingLevel: thinking}
	}
	body, err := json.Marshal(request{
		SystemInstruction: content{Parts: []part{{Text: system}}},
		Contents:          []content{{Role: "user", Parts: parts}},
		GenerationConfig:  gc,
	})
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(g.BaseURL, "/"), g.Model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.Key)
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return llm.SendFailed(ctx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return llm.Busy{Err: err}
	}
	busy := llm.BusyStatus(resp.StatusCode)
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		err = fmt.Errorf("gemini: HTTP %d: unreadable response", resp.StatusCode)
		if busy {
			return llm.Busy{Err: err}
		}
		return err
	}
	if r.Error != nil || resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("gemini: HTTP %d", resp.StatusCode)
		if r.Error != nil {
			err = fmt.Errorf("gemini: %d %s: %s", r.Error.Code, r.Error.Status, r.Error.Message)
		}
		if busy {
			return llm.Busy{Err: err}
		}
		return err
	}
	if r.PromptFeedback != nil && r.PromptFeedback.BlockReason != "" {
		return fmt.Errorf("gemini: blocked: %s", r.PromptFeedback.BlockReason)
	}
	if len(r.Candidates) == 0 {
		return fmt.Errorf("gemini: no answer")
	}
	var text strings.Builder
	for _, p := range r.Candidates[0].Content.Parts {
		if !p.Thought {
			text.WriteString(p.Text)
		}
	}
	if err := json.Unmarshal([]byte(text.String()), out); err != nil {
		return fmt.Errorf("gemini: bad JSON (finish %s): %w", r.Candidates[0].FinishReason, err)
	}
	return nil
}
