package api

import (
	"bytes"
	"strings"
	"testing"

	"orderbot/logx"
)

func captureLog(h *harness) *bytes.Buffer {
	var buf bytes.Buffer
	h.b.base = logx.New(&buf, logx.Options{})
	h.b.log = h.b.base
	return &buf
}

// A panic while handling one message is logged with that message's ids, and
// the bot keeps working.
func TestPanicIsLoggedAndSurvived(t *testing.T) {
	h := newHarness(t)
	logs := captureLog(h)
	h.llm.fn = func(Context) Interpretation { panic("boom") }
	id := h.say(islam, nil, mention)

	line := grepLine(logs.String(), "ERROR panic")
	for _, want := range []string{"event=message", "chat=g", "msg=" + id, "panic=boom", "stack="} {
		if !strings.Contains(line, want) {
			t.Errorf("panic line %q lacks %q", line, want)
		}
	}

	h.llm.fn = nil
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Restaurant: "Lamada", Confident: true}, mention)
	if !strings.Contains(logs.String(), "order opened") {
		t.Errorf("bot stopped working after the panic:\n%s", logs)
	}
}

// Every 🤔 is a WARN line with the reason, tagged with the message it was about.
func TestFailIsWarned(t *testing.T) {
	h := newHarness(t)
	logs := captureLog(h)
	id := h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true}, mention)
	line := grepLine(logs.String(), "WARN  not applied")
	if !strings.Contains(line, "msg="+id) || !strings.Contains(line, `why="Which restaurant?"`) {
		t.Errorf("got %q", line)
	}
	if h.b.log != h.b.base {
		t.Error("the event's log scope leaked past the event")
	}
}

func grepLine(logs, s string) string {
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}
