package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orderbot/api"
)

// server answers each request with the next reply (status, content) and
// records the requests.
func server(t *testing.T, replies ...[2]string) (*Client, *[]request) {
	t.Helper()
	var got []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("request to %s, auth %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		got = append(got, req)
		if len(replies) == 0 {
			t.Fatal("more requests than replies")
		}
		rep := replies[0]
		replies = replies[1:]
		if rep[0] != "200" {
			http.Error(w, "busy", map[string]int{"503": 503, "400": 400}[rep[0]])
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]any{"content": rep[1]}, "finish_reason": "stop"}}})
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL+"/v1/", "qwen", "k")
	c.Backoff = []time.Duration{time.Millisecond}
	return c, &got
}

func ok(content string) [2]string { return [2]string{"200", content} }

func TestInterpret(t *testing.T) {
	c, got := server(t, ok(`{"intent":"order_changes","confident":true,"ops":[{"op":"add","item":"pepsi","qty":1,"names":[]}]}`))
	in, err := c.Interpret(context.Background(), api.Context{Message: "add 1 pepsi"})
	if err != nil || in.Intent != api.IntentOrderChanges || len(in.Ops) != 1 || in.Ops[0].Item != "pepsi" {
		t.Fatalf("%+v %v", in, err)
	}
	req := (*got)[0]
	sys := req.Messages[0].Content.(string)
	if req.Model != "qwen" || !strings.Contains(sys, `"type": "object"`) || strings.Contains(sys, "OBJECT") ||
		strings.Contains(sys, "propertyOrdering") || req.TemplateArgs["enable_thinking"] != false {
		t.Fatalf("request: model %q, thinking %v, system prompt ends:\n%s", req.Model, req.TemplateArgs, sys[len(sys)-300:])
	}
}

// Thinking tags and code fences around the JSON are tolerated.
func TestDecodeTolerant(t *testing.T) {
	c, _ := server(t, ok("<think>hmm {not this}</think>\n```json\n{\"intent\":\"close\",\"confident\":true}\n```"))
	in, err := c.Interpret(context.Background(), api.Context{})
	if err != nil || in.Intent != api.IntentClose {
		t.Fatalf("%+v %v", in, err)
	}
}

// A reply that isn't JSON is sent back once, with the error, to be fixed.
func TestRepair(t *testing.T) {
	c, got := server(t, ok("Sure! The order is 2 lattes."), ok(`{"intent":"none","confident":true}`))
	in, err := c.Interpret(context.Background(), api.Context{})
	if err != nil || in.Intent != api.IntentNone || len(*got) != 2 {
		t.Fatalf("%+v %v, %d requests", in, err, len(*got))
	}
	msgs := (*got)[1].Messages
	if len(msgs) != 4 || msgs[2].Content != "Sure! The order is 2 lattes." || !strings.Contains(msgs[3].Content.(string), "only the JSON object") {
		t.Fatalf("repair messages: %+v", msgs)
	}

	c, _ = server(t, ok("no"), ok("still no"))
	if _, err := c.Interpret(context.Background(), api.Context{}); err == nil {
		t.Fatal("two bad replies accepted")
	}
}

// Busy servers are retried; client errors are not.
func TestRetries(t *testing.T) {
	c, got := server(t, [2]string{"503", ""}, [2]string{"503", ""}, ok(`{"intent":"none"}`))
	if _, err := c.Interpret(context.Background(), api.Context{}); err != nil || len(*got) != 3 {
		t.Fatalf("err %v after %d requests", err, len(*got))
	}
	c, got = server(t, [2]string{"400", ""})
	if _, err := c.Interpret(context.Background(), api.Context{}); err == nil || len(*got) != 1 {
		t.Fatalf("400: err %v after %d requests", err, len(*got))
	}
}

// The receipt photo goes as a data URL next to the order.
func TestReadReceiptSendsImage(t *testing.T) {
	c, got := server(t, ok(`{"is_receipt":true,"items":[{"name":"Latte","options":"","qty":1,"line_price":95}],"total":95}`))
	r, err := c.ReadReceipt(context.Background(), api.ReceiptContext{Restaurant: "Costa"}, []byte("png!"), "image/png")
	if err != nil || !r.IsReceipt || r.Total != 95 || len(r.Items) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	parts, _ := json.Marshal((*got)[0].Messages[1].Content)
	if !strings.Contains(string(parts), `"url":"data:image/png;base64,cG5nIQ=="`) || !strings.Contains(string(parts), `Costa`) {
		t.Fatalf("user parts: %s", parts)
	}
}
