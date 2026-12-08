package api

import (
	"strings"
	"testing"
)

// The bot introduces itself only for "@OrderQ introduce yourself", never on
// its own, and that doesn't go to the LLM.
func TestIntroducesItselfWhenAsked(t *testing.T) {
	h := newHarness(t)
	intros := func() int {
		n := 0
		for _, s := range h.msg.sent {
			if strings.HasPrefix(s.text, "👋 I'm *OrderQ*") && strings.Contains(s.text, `"@orderbot order from baraka`) {
				n++
			}
		}
		return n
	}
	h.say(ali, nil, text("introduce yourself"))
	h.say(ali, nil, text("@OrderQ welcome"), mention)
	h.say(ali, nil, text("@OrderQ introduce yourself to the group"), mention)
	if intros() != 0 {
		t.Fatalf("intro without the exact request: %v", h.msg.sent)
	}
	llmCalls := len(h.llm.calls)
	h.say(ali, nil, text("@201000000000 introduce yourself"), mention)
	h.say(omar, nil, text("@OrderQ Introduce yourself!"), mention)
	if intros() != 2 || len(h.llm.calls) != llmCalls {
		t.Fatalf("%d intros, %d llm calls", intros(), len(h.llm.calls)-llmCalls)
	}
	// A place named Welcome is an order.
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Welcome Cafe"},
		text("@OrderQ order from Welcome Cafe"), mention)
	if intros() != 2 || len(h.b.orders) != 1 || h.b.orders[0].Restaurant != "Welcome Cafe" {
		t.Fatalf("%d intros, %d orders", intros(), len(h.b.orders))
	}
}

func TestPrivateMessageGetsHelp(t *testing.T) {
	h := newHarness(t)
	h.say(ali, nil, func(m *Message) { m.ChatID, m.Private, m.Text = "ali", true, "hi" })
	if len(h.msg.sent) != 1 || h.msg.sent[0].chat != "ali" ||
		!strings.Contains(h.msg.sent[0].text, "*OrderQ* in 3 lines") {
		t.Fatalf("sent %v", h.msg.sent)
	}
	if len(h.llm.calls) != 0 {
		t.Fatal("private message went to the LLM")
	}
}

// "@OrderQ tips" posts the tips, without the LLM; "tips" alone does nothing.
func TestTipsWhenAsked(t *testing.T) {
	h := newHarness(t)
	tips := func() int {
		n := 0
		for _, s := range h.msg.sent {
			if strings.HasPrefix(s.text, "💡 *OrderQ* tips:") {
				n++
			}
		}
		return n
	}
	h.say(ali, nil, text("tips"))
	if tips() != 0 {
		t.Fatalf("tips without a mention: %v", h.msg.sent)
	}
	llmCalls := len(h.llm.calls)
	h.say(omar, nil, text("@OrderQ Tips!"), mention)
	if tips() != 1 || len(h.llm.calls) != llmCalls {
		t.Fatalf("%d tips, %d llm calls", tips(), len(h.llm.calls)-llmCalls)
	}
}
