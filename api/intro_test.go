package api

import (
	"strings"
	"testing"
)

// The bot introduces itself only when mentioned and asked, never on its own,
// and asking doesn't go to the LLM.
func TestIntroducesItselfWhenAsked(t *testing.T) {
	h := newHarness(t)
	intros := func() int {
		n := 0
		for _, s := range h.msg.sent {
			if strings.HasPrefix(s.text, "👋 I'm OrderQ") && strings.Contains(s.text, `"@orderbot order from baraka`) {
				n++
			}
		}
		return n
	}
	h.say(ali, nil, text("hi all"))
	h.say(ali, nil, text("welcome omar"))
	if intros() != 0 {
		t.Fatalf("intro without being asked: %v", h.msg.sent)
	}
	h.say(ali, nil, text("@201000000000 introduce yourself"), mention)
	h.say(omar, nil, text("@OrderQ Welcome!"), mention)
	if intros() != 2 || len(h.llm.calls) != 0 {
		t.Fatalf("%d intros, %d llm calls", intros(), len(h.llm.calls))
	}
}

func TestPrivateMessageGetsHelp(t *testing.T) {
	h := newHarness(t)
	h.say(ali, nil, func(m *Message) { m.ChatID, m.Private, m.Text = "ali", true, "hi" })
	if len(h.msg.sent) != 1 || h.msg.sent[0].chat != "ali" ||
		!strings.Contains(h.msg.sent[0].text, "OrderQ in 3 lines") {
		t.Fatalf("sent %v", h.msg.sent)
	}
	if len(h.llm.calls) != 0 {
		t.Fatal("private message went to the LLM")
	}
}
