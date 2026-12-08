package api

import (
	"strings"
	"testing"
	"time"
)

func TestAskWhichOrderForAMessage(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary", CloseInMinutes: 30}, mention)
	lamada, koshary := h.b.orders[0], h.b.orders[1]

	// Ambiguous: the bot lists the open orders and asks.
	add := &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}}
	orig := h.say(omar, add)
	q := h.lastSent()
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
	if !strings.HasSuffix(h.msg.edits[q.id], "→ Koshary (Ali)") {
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
	h.say(islam, nil, func(m *Message) { m.Text = "Costa order:\n- 1x corto (islam)" })
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	if len(h.b.orders) != 2 {
		t.Fatalf("%d orders", len(h.b.orders))
	}

	h.say(omar, nil, func(m *Message) { m.Text = "Costa order:\n- 1x corto (islam)\n- 1x latte (omar)" })
	q := h.lastSent()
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
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true}, replyTo(h.b.orders[0].StartMsgID))
	h.say(ali, &Interpretation{Intent: IntentClose, Confident: true}, replyTo(h.b.orders[1].StartMsgID))
	h.llm.receipt = Receipt{IsReceipt: true, Items: []ReceiptItem{{"Classic Corto", "", 1, 70}}, Total: 70,
		Candidates: []Candidate{{1, 1, true}}}
	photo := h.say(islam, nil, func(m *Message) { m.ImageID = "jpeg" })
	q = h.lastSent()
	if !strings.Contains(q.text, "which order is this for?") || h.llm.receipts != 1 { // read once to see it's a receipt
		t.Fatalf("photo question:\n%s", q.text)
	}
	h.say(islam, nil, replyTo(q.id), func(m *Message) { m.Text = "Costa" }) // a name is ambiguous here
	if h.llm.receipts != 1 {
		t.Fatal("ambiguous name accepted")
	}
	h.say(islam, nil, replyTo(q.id), func(m *Message) { m.Text = "2" })
	if h.llm.receipts != 2 || h.b.orders[1].Status != StatusSplit || h.msg.reactions[photo] != ReactOK {
		t.Fatalf("receipt not applied to order 2: status %s", h.b.orders[1].Status)
	}
	if !strings.HasSuffix(h.msg.edits[q.id], "→ Costa (Ali)") {
		t.Fatalf("question doesn't say which Costa:\n%s", h.msg.edits[q.id])
	}

	// Order 2 is split now (islam still owes on it): it only waits for payments,
	// so his next photo goes straight to order 1, with no question.
	sent := len(h.msg.sent)
	// (The fake receipt doesn't match order 1, so it's 🤔; what matters is
	// that it was read for order 1.)
	photo = h.say(islam, nil, func(m *Message) { m.ImageID = "jpeg" })
	if h.llm.receipts != 3 || h.msg.reactions[photo] != ReactHuh ||
		!strings.HasPrefix(h.lastSent().text, "That receipt doesn't match the Costa order (Islam Ahmed)") {
		t.Fatalf("photo not read for the closed order: %d receipts, reaction %q", h.llm.receipts, h.msg.reactions[photo])
	}
	for _, m := range h.msg.sent[sent:] {
		if strings.Contains(m.text, "which order") {
			t.Fatalf("asked about a split order:\n%s", m.text)
		}
	}
}

func TestOldQuestionsAreForgotten(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	old := h.lastSent()
	h.now = h.now.Add(3 * time.Hour)
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "fries"}}})
	// The 3-hour-old question no longer takes an answer.
	id := h.say(omar, nil, replyTo(old.id), text("1"))
	if _, reacted := h.msg.reactions[id]; reacted || len(h.b.orders[0].Lines) != 0 {
		t.Fatal("an old question was answered")
	}
}
