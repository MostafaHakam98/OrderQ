package api

import (
	"strings"
	"testing"
	"time"
)

func lastSent(h *harness) sent { return h.msg.sent[len(h.msg.sent)-1] }

func TestAskWhichOrderForAMessage(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary", CloseInMinutes: 30}, mention)
	lamada, koshary := h.b.orders[0], h.b.orders[1]

	// Ambiguous: the bot lists the open orders and asks.
	add := &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}}
	orig := h.say(omar, add)
	q := lastSent(h)
	for _, want := range []string{"Omar, which order is this for?", "1. Lamada (Islam Ahmed): open", "2. Koshary (Ali): open, closes 12:30", "Reply to this message with the number."} {
		if !strings.Contains(q.text, want) {
			t.Fatalf("question missing %q:\n%s", want, q.text)
		}
	}
	if len(lamada.Lines)+len(koshary.Lines) != 0 {
		t.Fatal("applied before choosing")
	}
	calls := len(h.llm.calls)

	// Someone else answering is ignored; a wrong number gets 🤔.
	h.say(ali, nil, replyTo(q.id), func(m *Message) { m.Text = "1" })
	id := h.say(omar, nil, replyTo(q.id), func(m *Message) { m.Text = "5" })
	if h.msg.reactions[id] != ReactHuh || len(lamada.Lines)+len(koshary.Lines) != 0 {
		t.Fatal("wrong answer handled")
	}

	// Omar answers 2: the original message goes to Koshary, without another LLM call.
	id = h.say(omar, nil, replyTo(q.id), func(m *Message) { m.Text = "2" })
	if len(koshary.Lines) != 1 || len(lamada.Lines) != 0 || koshary.Lines[0].OwnerID != omar.ID {
		t.Fatalf("not applied to Koshary: %+v", koshary.Lines)
	}
	if h.msg.reactions[orig] != ReactOK || h.msg.reactions[id] != ReactOK || len(h.llm.calls) != calls {
		t.Fatal("reactions or extra LLM call")
	}
	if !strings.HasSuffix(h.msg.edits[q.id], "→ Koshary") {
		t.Fatalf("question not updated:\n%s", h.msg.edits[q.id])
	}
	// Answering again does nothing (the question is done).
	h.say(omar, nil, replyTo(q.id), func(m *Message) { m.Text = "1" })
	if len(lamada.Lines) != 0 {
		t.Fatal("answered twice")
	}
}

func TestAskWhichOrderForAListAndAPhoto(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	// Two Costa orders open (the second one opened by replying, so it is separate).
	first := h.say(islam, nil, func(m *Message) { m.Text = "Costa order:\n- 1x corto (islam)" })
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	if len(h.b.orders) != 2 {
		t.Fatalf("%d orders", len(h.b.orders))
	}
	_ = first

	h.say(omar, nil, func(m *Message) { m.Text = "Costa order:\n- 1x corto (islam)\n- 1x latte (omar)" })
	q := lastSent(h)
	if !strings.Contains(q.text, "1. Costa (Islam Ahmed)") || !strings.Contains(q.text, "2. Costa (Ali)") {
		t.Fatalf("question:\n%s", q.text)
	}
	h.say(omar, nil, replyTo(q.id), func(m *Message) { m.Text = "1" })
	if len(h.b.orders[0].Lines) != 2 || len(h.b.orders[1].Lines) != 0 {
		t.Fatal("list not merged into the first Costa order")
	}

	// Islam is in both orders after adding to the second, so his receipt photo is ambiguous too.
	h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, OrderRef: "x",
		Ops: []Op{{Op: "add", Item: "corto"}}}, replyTo(h.b.orders[1].StartMsgID))
	for _, o := range h.b.orders {
		o.Status = StatusClosed
	}
	h.llm.receipt = Receipt{IsReceipt: true, Items: []ReceiptItem{{"Classic Corto", "", 1, 70}}, Total: 70,
		Candidates: []Candidate{{1, 1, true}}}
	photo := h.say(islam, nil, func(m *Message) { m.ImageID = "jpeg" })
	q = lastSent(h)
	if !strings.Contains(q.text, "which order is this for?") || h.llm.receipts != 0 {
		t.Fatalf("photo question:\n%s", q.text)
	}
	h.say(islam, nil, replyTo(q.id), func(m *Message) { m.Text = "Costa" }) // a name is ambiguous here
	if h.llm.receipts != 0 {
		t.Fatal("ambiguous name accepted")
	}
	h.say(islam, nil, replyTo(q.id), func(m *Message) { m.Text = "2" })
	if h.llm.receipts != 1 || h.b.orders[1].Status != StatusSplit || h.msg.reactions[photo] != ReactOK {
		t.Fatalf("receipt not applied to order 2: status %s", h.b.orders[1].Status)
	}
}

func TestOldQuestionsAreForgotten(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	h.now = h.now.Add(3 * time.Hour)
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "fries"}}})
	if len(h.b.pending) != 1 {
		t.Fatalf("%d pending questions", len(h.b.pending))
	}
}
