package api

import (
	"strings"
	"testing"
)

func TestIntroducesItselfOncePerGroup(t *testing.T) {
	h := newHarness(t)
	inNew := func(m *Message) { m.ChatID = "new" }
	intros := func() int {
		n := 0
		for _, s := range h.msg.sent {
			if s.chat == "new" && strings.HasPrefix(s.text, "👋 I'm OrderQ") {
				n++
			}
		}
		return n
	}

	h.say(ali, nil, inNew)
	if intros() != 1 || !strings.Contains(h.msg.sent[0].text, `"@orderbot order from Costa`) {
		t.Fatalf("first message: %d intros, sent %v", intros(), h.msg.sent)
	}
	h.say(omar, nil, inNew)
	h.restart()
	h.say(ali, nil, inNew)
	if intros() != 1 {
		t.Fatalf("intro posted %d times", intros())
	}
}

func TestPrivateMessageGetsHelp(t *testing.T) {
	h := newHarness(t)
	h.say(ali, nil, func(m *Message) { m.ChatID, m.Private, m.Text = "ali", true, "hi" })
	if len(h.msg.sent) != 1 || h.msg.sent[0].chat != "ali" ||
		!strings.Contains(h.msg.sent[0].text, "OrderQ collects your group's food order") {
		t.Fatalf("sent %v", h.msg.sent)
	}
	if len(h.llm.calls) != 0 {
		t.Fatal("private message went to the LLM")
	}
}
