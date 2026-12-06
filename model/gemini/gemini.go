// Package gemini implements api.Model with Google's Gemini API over plain HTTP.
package gemini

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
	"strings"
	"time"

	"orderbot/api"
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
	// Retries is how many times a call is retried when the model is
	// unavailable (503), rate limited (429), has a server error, or the
	// connection fails. Backoff is the wait before each retry.
	Retries int
	Backoff []time.Duration
	Log     *slog.Logger
}

// DefaultRetries is used by New: 1 try + 3 retries = 4 attempts.
const DefaultRetries = 3

// New returns a Gemini client.
func New(key, model, thinking string) *Gemini {
	if model == "" {
		model = DefaultModel
	}
	if thinking == "" {
		thinking = DefaultThinking
	}
	return &Gemini{Key: key, Model: model, Thinking: thinking, BaseURL: "https://generativelanguage.googleapis.com",
		HTTP: &http.Client{Timeout: 60 * time.Second}, Retries: DefaultRetries,
		Backoff: []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}, Log: slog.Default()}
}

const systemPrompt = `You read one message from a group chat where friends order food together, and you return JSON describing it. Messages can be English, Arabic, or Franco-Arabic (Arabic written in Latin letters, with digits like 2, 3, 5, 7 for Arabic sounds).

The input JSON has: bot_username (the bot's @name), message (the text), reply_to_order (set if the message replies to an order), known_restaurants, and orders (the active orders in this group: ref = restaurant name, status "open" = collecting items or "closed" = waiting for prices, lines = current numbered lines, known_items and aliases for that restaurant).

Pick exactly one intent:
- open_order: someone asks the bot to start a group order from a restaurant ("@bot order from Lamada", "@bot yalla nottlob men Lamada"). Set restaurant (use the exact spelling from known_restaurants if it is the same place). If a duration is given ("30 min", "nos sa3a" = 30) set close_in_minutes; if a clock time is given ("cutoff 9:20", "till 2pm") set cutoff as "H:MM" (24-hour if you can tell, e.g. "14:00").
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
- Per-person options: if a name carries an option ("Hakam spicy", "Aloush no onion"), the people did not all order the same thing. Split it into one line per variant, with the option added to the item, each name only once per line. "5x 3 strips (Hakam spicy, Yasser, Aloush, Aloush spicy, Yasser spicy)" -> {item "3 strips", qty 2, names [Yasser, Aloush]} and {item "3 strips spicy", qty 3, names [Hakam, Aloush, Yasser]}. The quantities of the split lines must add up to the original quantity. Names are people only, never options.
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
	order := []string{"intent", "confident", "order_ref", "restaurant", "close_in_minutes", "cutoff", "lines", "ops",
		"prices", "total", "delivery", "rename_line", "rename_to", "merge_from", "merge_into", "identity"}
	return map[string]any{
		"type":             "OBJECT",
		"required":         order,
		"propertyOrdering": order,
		"properties": map[string]any{
			"intent":           map[string]any{"type": "STRING", "enum": api.Intents},
			"confident":        map[string]any{"type": "BOOLEAN"},
			"order_ref":        str,
			"restaurant":       str,
			"close_in_minutes": integer,
			"cutoff":           str,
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
	err = g.generate(ctx, g.Thinking, systemPrompt, []part{{Text: string(input)}}, schema(), &out)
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
	err = g.generate(ctx, thinking, receiptPrompt, parts, receiptSchema(), &out)
	return out, err
}

// retryable marks errors worth another try: the model is busy or down.
type retryable struct{ error }

func (g *Gemini) generate(ctx context.Context, thinking, system string, parts []part, schema map[string]any, out any) error {
	var err error
	for attempt := 0; ; attempt++ {
		err = g.generateOnce(ctx, thinking, system, parts, schema, out)
		var r retryable
		if err == nil || !errors.As(err, &r) || attempt >= g.Retries {
			if r.error != nil {
				return r.error
			}
			return err
		}
		wait := 5 * time.Second
		if len(g.Backoff) > 0 {
			wait = g.Backoff[min(attempt, len(g.Backoff)-1)]
		}
		if g.Log != nil {
			g.Log.Warn("gemini busy, retrying", "attempt", fmt.Sprintf("%d/%d", attempt+2, g.Retries+1), "wait", wait, "err", r.error)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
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
		var timeout interface{ Timeout() bool }
		if ctx.Err() != nil || (errors.As(err, &timeout) && timeout.Timeout()) {
			return err // already waited a long time: don't retry
		}
		return retryable{err} // connection refused / reset
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return retryable{err}
	}
	busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusInternalServerError ||
		resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable ||
		resp.StatusCode == http.StatusGatewayTimeout
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		err = fmt.Errorf("gemini: HTTP %d: unreadable response", resp.StatusCode)
		if busy {
			return retryable{err}
		}
		return err
	}
	if r.Error != nil || resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("gemini: HTTP %d", resp.StatusCode)
		if r.Error != nil {
			err = fmt.Errorf("gemini: %d %s: %s", r.Error.Code, r.Error.Status, r.Error.Message)
		}
		if busy {
			return retryable{err}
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

const receiptPrompt = `You get a photo of a food delivery receipt or order summary (any app or language), and the group order it belongs to (order_lines: numbered lines with item text as people wrote it, qty, and names).

First decide is_receipt: true only if the photo is an order receipt / order summary with item prices. Otherwise return is_receipt=false and nothing else.

Read the receipt:
- items: every item line in order. name = the item name ("Cappuccino"); options = the smaller text under or next to it, as written ("Massimo, Skimmed Milk, Regular"), or "" if none; qty; line_price = the price shown for that line (for all its units).
- fees: every non-item amount that changes the total: delivery fee (kind "delivery"), rider/driver tip (kind "tip"), service fee (kind "service"), tax/VAT (kind "tax"), discounts, vouchers or promos (kind "discount", amount NEGATIVE), anything else (kind "other").
- subtotal and total as printed.

Then list candidates: for each order line, every receipt item it could be. Do not count quantities; the program distributes them.
- same_item = true when the receipt item is what was ordered: same product, allowing shortened names, other languages (the receipt may be in Arabic while the order is in English or Franco-Arabic: "3 strips" = "وجبه استربس 3 قطع", "spicy" = "حار", "3adi"/regular = "عادي", "white meat" = "صدور", "dark meat" = "وراك", "3eish" = "عيش"), size letters (coffee: "M"/medium = Medio, "L"/large = Massimo, "S"/small = Primo) and default options (no milk named = the default milk; no "spicy" = the regular/عادي version).
- An order line can have several same_item candidates (one item over two receipt lines), and a receipt item can be a candidate for several order lines.
- same_item = false: also list receipt items that are a different product but could have replaced the ordered one (a substitution, like a flat white that came as a cappuccino, or regular that came as spicy). These are only used for units that have no same item left.
- Order line numbers and receipt item numbers both start at 1.

Amounts are plain numbers (EGP), e.g. 230 or 25.99.`

func receiptSchema() map[string]any {
	str := map[string]any{"type": "STRING"}
	integer := map[string]any{"type": "INTEGER"}
	number := map[string]any{"type": "NUMBER"}
	obj := func(props map[string]any, order ...string) map[string]any {
		return map[string]any{"type": "OBJECT", "properties": props, "required": order, "propertyOrdering": order}
	}
	order := []string{"is_receipt", "items", "subtotal", "fees", "total", "candidates"}
	return obj(map[string]any{
		"is_receipt": map[string]any{"type": "BOOLEAN"},
		"items": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"name": str, "options": str, "qty": integer, "line_price": number,
		}, "name", "options", "qty", "line_price")},
		"subtotal": number,
		"fees": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"label":  str,
			"kind":   map[string]any{"type": "STRING", "enum": []string{"delivery", "tip", "service", "tax", "discount", "other"}},
			"amount": number,
		}, "label", "kind", "amount")},
		"total": number,
		"candidates": map[string]any{"type": "ARRAY", "items": obj(map[string]any{
			"order_line": integer, "receipt_item": integer, "same_item": map[string]any{"type": "BOOLEAN"},
		}, "order_line", "receipt_item", "same_item")},
	}, order...)
}
