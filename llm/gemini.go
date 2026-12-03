// Package llm implements bot.Interpreter with Google's Gemini API over plain HTTP.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"orderbot/bot"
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
		HTTP: &http.Client{Timeout: 60 * time.Second}}
}

const systemPrompt = `You read one message from a group chat where friends order food together, and you return JSON describing it. Messages can be English, Arabic, or Franco-Arabic (Arabic written in Latin letters, with digits like 2, 3, 5, 7 for Arabic sounds).

The input JSON has: bot_username (the bot's @name), message (the text), reply_to_order (set if the message replies to an order), known_restaurants, and orders (the active orders in this group: ref = restaurant name, status "open" = collecting items or "closed" = waiting for prices, lines = current numbered lines, known_items and aliases for that restaurant).

Pick exactly one intent:
- open_order: someone asks the bot to start a group order from a restaurant ("@bot order from Lamada", "@bot yalla nottlob men Lamada"). Set restaurant (use the exact spelling from known_restaurants if it is the same place) and close_in_minutes if a time is given ("30 min", "nos sa3a" = 30, "till 2pm" -> minutes from now is unknown, so leave 0).
- order_list: the message is a whole order list, usually a header like "Lamada order:" followed by item lines. Return EVERY line of the list in lines.
- order_changes: the sender adds, removes, or changes items in free text ("add 1 pepsi for me", "zawed 2 batates", "remove my fries", "make mine 2"). Return ops: op "add" (qty to add), "remove" (qty to remove, 0 = all), or "set_qty" (new qty).
- close: the person who started the order says it is complete / they are ordering now ("close it", "khalas", "I'm ordering").
- cancel: cancel the order.
- set_prices: unit prices for line numbers of a closed order ("1 is 85, 2 is 15", "sauces 10 each" -> every sauce line). Use the line numbers n from orders[].lines.
- set_total: the receipt total and delivery fee ("total 612 delivery 25"). If the same message also gives prices, include them in prices.
- rename: rename line rename_line to rename_to ("call 3 crispy tortella").
- merge: line merge_from is the same item as line merge_into ("1 and 3 are the same" -> merge_from 3, merge_into 1).
- identity: the sender says who they are ("@bot I'm marven", "ana marven") -> identity = the name.
- none: anything else: chatter, questions, jokes, messages that are not about the order.

Item lines (for lines and ops):
- qty is the number of that item; if no number is written, qty = 1. "4x", "x4", "4 ", "٤" are all quantity 4.
- item is the item text only: no quantity, no bullet, no names. Keep modifiers that change the item ("not spicy", "xl", "no garlic"). Keep the original wording and spelling, EXCEPT: if it is clearly the same as a known_items entry, an aliases key, or an item already in that order's lines, use that exact existing spelling, so the same item is always written the same way.
- names: people written next to the item, usually in parentheses: "(amged, islam)" -> two names with qty 0; "(amged 3, islam 1)" -> names with their own qty. "for omar" -> name omar. If no name is written, or it is for the sender ("for me", "liya"), names = [].
- Do not invent items, names, or numbers that are not in the message.

order_ref: the ref of the order the message is about, if you can tell (a header like "Lamada order:", reply_to_order, or the restaurant is mentioned). Use the exact ref string. Leave it empty if you can't tell.

confident: true only if you are sure about the intent and every value you returned. If anything is unclear (which item, which line, which amount), set confident = false.

Prices and amounts are in EGP, as plain numbers (85, 12.5). Leave fields you don't use empty or 0.`

func nameQtySchema() map[string]any {
	return map[string]any{"type": "OBJECT", "properties": map[string]any{
		"name": map[string]any{"type": "STRING"},
		"qty":  map[string]any{"type": "INTEGER"},
	}, "required": []string{"name", "qty"}}
}

func schema() map[string]any {
	str := map[string]any{"type": "STRING"}
	integer := map[string]any{"type": "INTEGER"}
	number := map[string]any{"type": "NUMBER"}
	names := map[string]any{"type": "ARRAY", "items": nameQtySchema()}
	// Every field is required: Gemini tends to leave out optional fields
	// (it returned no "lines" for a full list). Unused fields come back empty.
	order := []string{"intent", "confident", "order_ref", "restaurant", "close_in_minutes", "lines", "ops",
		"prices", "total", "delivery", "rename_line", "rename_to", "merge_from", "merge_into", "identity"}
	return map[string]any{
		"type":             "OBJECT",
		"required":         order,
		"propertyOrdering": order,
		"properties": map[string]any{
			"intent":           map[string]any{"type": "STRING", "enum": bot.Intents},
			"confident":        map[string]any{"type": "BOOLEAN"},
			"order_ref":        str,
			"restaurant":       str,
			"close_in_minutes": integer,
			"lines": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{"item": str, "qty": integer, "names": names},
				"required":   []string{"item", "qty", "names"}}},
			"ops": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{
					"op":    map[string]any{"type": "STRING", "enum": []string{"add", "remove", "set_qty"}},
					"item":  str,
					"qty":   integer,
					"names": names,
				},
				"required": []string{"op", "item", "qty", "names"}}},
			"prices": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "OBJECT",
				"properties": map[string]any{"line": integer, "unit_price": number},
				"required":   []string{"line", "unit_price"}}},
			"total":       number,
			"delivery":    number,
			"rename_line": integer,
			"rename_to":   str,
			"merge_from":  integer,
			"merge_into":  integer,
			"identity":    str,
		},
	}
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
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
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
func (g *Gemini) Interpret(ctx context.Context, c bot.Context) (bot.Interpretation, error) {
	var out bot.Interpretation
	input, err := json.Marshal(c)
	if err != nil {
		return out, err
	}
	gc := generationConfig{ResponseMimeType: "application/json", ResponseSchema: schema()}
	if g.Thinking != "" && g.Thinking != "off" {
		gc.ThinkingConfig = &thinkingConfig{ThinkingLevel: g.Thinking}
	}
	body, err := json.Marshal(request{
		SystemInstruction: content{Parts: []part{{Text: systemPrompt}}},
		Contents:          []content{{Role: "user", Parts: []part{{Text: string(input)}}}},
		GenerationConfig:  gc,
	})
	if err != nil {
		return out, err
	}
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(g.BaseURL, "/"), g.Model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.Key)
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return out, fmt.Errorf("gemini: HTTP %d: unreadable response", resp.StatusCode)
	}
	if r.Error != nil {
		return out, fmt.Errorf("gemini: %d %s: %s", r.Error.Code, r.Error.Status, r.Error.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("gemini: HTTP %d", resp.StatusCode)
	}
	if r.PromptFeedback != nil && r.PromptFeedback.BlockReason != "" {
		return out, fmt.Errorf("gemini: blocked: %s", r.PromptFeedback.BlockReason)
	}
	if len(r.Candidates) == 0 {
		return out, fmt.Errorf("gemini: no answer")
	}
	var text strings.Builder
	for _, p := range r.Candidates[0].Content.Parts {
		if !p.Thought {
			text.WriteString(p.Text)
		}
	}
	if err := json.Unmarshal([]byte(text.String()), &out); err != nil {
		return out, fmt.Errorf("gemini: bad JSON (finish %s): %w", r.Candidates[0].FinishReason, err)
	}
	return out, nil
}
