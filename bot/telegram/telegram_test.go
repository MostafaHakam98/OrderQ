package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"orderbot/api"
)

type recorder struct {
	mu        sync.Mutex
	messages  []api.Message
	reactions []api.Reaction
}

func (r *recorder) HandleMessage(_ context.Context, m api.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, m)
}

func (r *recorder) HandleReaction(_ context.Context, x api.Reaction) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reactions = append(r.reactions, x)
}

func TestRunAndSend(t *testing.T) {
	var mu sync.Mutex
	calls := map[string][]map[string]any{}
	served := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		body, _ := io.ReadAll(r.Body)
		var params map[string]any
		json.Unmarshal(body, &params)
		mu.Lock()
		calls[method] = append(calls[method], params)
		first := !served
		if method == "getUpdates" {
			served = true
		}
		mu.Unlock()
		switch method {
		case "getMe":
			w.Write([]byte(`{"ok":true,"result":{"id":99,"is_bot":true,"first_name":"Order","username":"OrderBot"}}`))
		case "getUpdates":
			if !first {
				w.Write([]byte(`{"ok":true,"result":[]}`))
				return
			}
			w.Write([]byte(`{"ok":true,"result":[
				{"update_id":1,"message":{"message_id":10,"from":{"id":5,"first_name":"Marven","last_name":"Fawzy","username":"marv"},
					"chat":{"id":-100,"type":"supergroup"},"text":"@orderbot order from Lamada","entities":[{"type":"mention","offset":0,"length":9},{"type":"text_mention","offset":10,"length":5,"user":{"id":6,"first_name":"Youssef","last_name":"Ouf"}}],"photo":[{"file_id":"small"},{"file_id":"big"}],
					"reply_to_message":{"message_id":7,"from":{"id":99,"is_bot":true,"first_name":"Order"},"chat":{"id":-100,"type":"supergroup"}}}},
				{"update_id":2,"message_reaction":{"chat":{"id":-100,"type":"supergroup"},"message_id":12,"user":{"id":5,"first_name":"Marven"},
					"old_reaction":[{"type":"emoji","emoji":"🔥"}],"new_reaction":[{"type":"emoji","emoji":"👍"}]}}
			]}`))
		case "sendMessage":
			w.Write([]byte(`{"ok":true,"result":{"message_id":55,"chat":{"id":-100,"type":"supergroup"}}}`))
		case "getFile":
			w.Write([]byte(`{"ok":true,"result":{"file_id":"F1","file_path":"photos/f1.jpg"}}`))
		case "f1.jpg":
			w.Write([]byte("\xff\xd8\xff\xe0jpegdata"))
		case "editMessageText":
			w.Write([]byte(`{"ok":false,"description":"Bad Request: message is not modified"}`))
		default:
			w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()

	c := New("TOKEN", nil)
	c.base = srv.URL
	if name, err := c.Connect(context.Background()); err != nil || name != "OrderBot" {
		t.Fatalf("connect: %v %q", err, name)
	}

	rec := &recorder{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx, rec); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec.mu.Lock()
		n := len(rec.messages) + len(rec.reactions)
		rec.mu.Unlock()
		if n >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if len(rec.messages) != 1 {
		t.Fatalf("messages: %+v", rec.messages)
	}
	m := rec.messages[0]
	if m.ChatID != "-100" || m.MsgID != "10" || !m.MentionsBot || !m.ReplyToBot || m.ReplyToMsgID != "7" ||
		m.From.Name != "Marven Fawzy" || m.From.Username != "marv" || m.Private || m.ImageID != "big" ||
		len(m.Mentions) != 1 || m.Mentions[0].ID != "6" || m.Mentions[0].Name != "Youssef Ouf" {
		t.Fatalf("message: %+v", m)
	}
	added, removed := 0, 0
	for _, r := range rec.reactions {
		if r.Emoji == "👍" && r.Added && r.MsgID == "12" && r.From.ID == "5" {
			added++
		}
		if r.Emoji == "🔥" && !r.Added {
			removed++
		}
	}
	if added != 1 || removed != 1 {
		t.Fatalf("reactions: %+v", rec.reactions)
	}
	mu.Lock()
	allowed := calls["getUpdates"][0]["allowed_updates"]
	mu.Unlock()
	if !strings.Contains(strings.Join(toStrings(allowed), ","), "message_reaction") {
		t.Fatal("message_reaction updates not requested")
	}

	id, err := c.SendText(context.Background(), "-100", "hi")
	if err != nil || id != "55" {
		t.Fatalf("send: %v %q", err, id)
	}
	if err := c.EditText(context.Background(), "-100", "55", "hi"); err != nil {
		t.Fatalf("'not modified' should not be an error: %v", err)
	}
	if err := c.React(context.Background(), "-100", "10", "👍"); err != nil {
		t.Fatal(err)
	}
	data, mime, err := c.FetchImage(context.Background(), "F1")
	if err != nil || mime != "image/jpeg" || len(data) == 0 {
		t.Fatalf("fetch: %v %q %d", err, mime, len(data))
	}
}

func toStrings(v any) []string {
	var out []string
	if xs, ok := v.([]any); ok {
		for _, x := range xs {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}
