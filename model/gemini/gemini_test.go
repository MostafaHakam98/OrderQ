package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"orderbot/api"
)

func TestInterpret(t *testing.T) {
	var got request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/m1:generateContent" || r.Header.Get("x-goog-api-key") != "k" {
			t.Errorf("bad request %s %q", r.URL.Path, r.Header.Get("x-goog-api-key"))
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Error(err)
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[
			{"text":"thinking...","thought":true},
			{"text":"{\"intent\":\"order_list\",\"confident\":true,\"order_ref\":\"Lamada\",\"lines\":[{\"item\":\"crispy zinger tortella\",\"qty\":4,\"names\":[{\"name\":\"amged\",\"qty\":0},{\"name\":\"islam\",\"qty\":0}]}]}"}
		]},"finishReason":"STOP"}]}`))
	}))
	defer srv.Close()

	g := New("k", "m1", "")
	g.BaseURL = srv.URL
	in, err := g.Interpret(context.Background(), api.Context{Message: "Lamada order:\n- 4x crispy zinger tortella(amged, islam)"})
	if err != nil {
		t.Fatal(err)
	}
	if in.Intent != api.IntentOrderList || !in.Confident || len(in.Lines) != 1 || in.Lines[0].Qty != 4 || len(in.Lines[0].Names) != 2 {
		t.Fatalf("got %+v", in)
	}
	if got.GenerationConfig.ResponseMimeType != "application/json" || got.GenerationConfig.ResponseSchema == nil {
		t.Fatal("JSON output not requested")
	}
	if got.GenerationConfig.ThinkingConfig == nil || got.GenerationConfig.ThinkingConfig.ThinkingLevel != "minimal" {
		t.Fatal("thinking level not set")
	}
	if !strings.Contains(got.Contents[0].Parts[0].Text, "crispy zinger tortella") {
		t.Fatal("message not sent")
	}
}

func TestInterpretAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		w.Write([]byte(`{"error":{"code":429,"message":"quota","status":"RESOURCE_EXHAUSTED"}}`))
	}))
	defer srv.Close()
	g := New("k", "", "")
	g.BaseURL, g.Retries = srv.URL, 0
	if _, err := g.Interpret(context.Background(), api.Context{}); err == nil || !strings.Contains(err.Error(), "RESOURCE_EXHAUSTED") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadReceipt(t *testing.T) {
	var got request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &got)
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"is_receipt\":true,\"items\":[{\"name\":\"Classic Corto\",\"options\":\"Full Cream Milk, Regular\",\"qty\":1,\"line_price\":70}],\"subtotal\":70,\"fees\":[{\"label\":\"Rider tip\",\"kind\":\"tip\",\"amount\":10}],\"total\":80,\"candidates\":[{\"order_line\":1,\"receipt_item\":1,\"same_item\":true}]}"}]}}]}`))
	}))
	defer srv.Close()
	g := New("k", "m1", "")
	g.BaseURL = srv.URL
	r, err := g.ReadReceipt(context.Background(), api.ReceiptContext{Restaurant: "Costa"}, []byte("img"), "image/png")
	if err != nil || !r.IsReceipt || r.Items[0].Official() != "Classic Corto (Full Cream Milk, Regular)" || r.Fees[0].Kind != "tip" {
		t.Fatalf("got %+v %v", r, err)
	}
	p := got.Contents[0].Parts[0]
	if p.InlineData == nil || p.InlineData.MimeType != "image/png" || p.InlineData.Data != "aW1n" {
		t.Fatalf("image not sent: %+v", p)
	}
	if got.GenerationConfig.ThinkingConfig.ThinkingLevel != "low" {
		t.Fatal("receipts should think at least low")
	}
}

func TestRetriesWhenUnavailable(t *testing.T) {
	calls := 0
	status := 503
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls <= 2 {
			w.WriteHeader(status)
			w.Write([]byte(`{"error":{"code":503,"message":"high demand","status":"UNAVAILABLE"}}`))
			return
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{\"intent\":\"none\",\"confident\":true}"}]}}]}`))
	}))
	defer srv.Close()
	g := New("k", "m1", "")
	g.BaseURL, g.Backoff, g.Log = srv.URL, []time.Duration{time.Millisecond}, nil

	// Two 503s, then success: within the default 2 retries.
	in, err := g.Interpret(context.Background(), api.Context{})
	if err != nil || in.Intent != "none" || calls != 3 {
		t.Fatalf("err %v, intent %q, calls %d", err, in.Intent, calls)
	}

	// With 1 retry the second 503 is final.
	calls, g.Retries = 0, 1
	if _, err := g.Interpret(context.Background(), api.Context{}); err == nil || !strings.Contains(err.Error(), "UNAVAILABLE") || calls != 2 {
		t.Fatalf("err %v, calls %d", err, calls)
	}

	// A bad request is not retried.
	calls, g.Retries, status = 0, 2, 400
	if _, err := g.Interpret(context.Background(), api.Context{}); err == nil || calls != 1 {
		t.Fatalf("400 retried: calls %d", calls)
	}
}
