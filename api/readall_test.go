package api

import (
	"strings"
	"testing"
)

func readAllHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.config.ReadAll = true
	h.restart()
	return h
}

// The Costa round from the real group: an invitation, a free-text reply, and
// chatter around it.
func TestReadAllCosta(t *testing.T) {
	h := readAllHarness(t)
	ouf, aisha := Member{ID: "10", Name: "Youssef Ouf"}, Member{ID: "11", Name: "Aisha Nashed"}

	id := h.say(ouf, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, text("Had 3ayz costa ?"))
	if len(h.b.orders) != 1 || h.msg.reactions[id] != ReactOK {
		t.Fatalf("invitation: %d orders, %q", len(h.b.orders), h.msg.reactions[id])
	}
	h.say(aisha, nil, text("Mmken ana")) // the model answers none
	id = h.say(aisha, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: OpAdd, Item: "latte medium full cream milk", Qty: 1}}},
		text("Latte medium full cream milk"))
	if o := h.b.orders[0]; h.msg.reactions[id] != ReactOK || len(o.Lines) != 1 || o.Lines[0].OwnerID != aisha.ID {
		t.Fatalf("reply: %q %+v", h.msg.reactions[id], o.Lines)
	}

	// The model saw the conversation, with people as labels, never names.
	c := h.llm.calls[2]
	if len(c.Recent) != 2 || c.Recent[0] != (ChatLine{From: "person 1", Text: "Had 3ayz costa ?"}) || c.Recent[1].From != "sender" {
		t.Fatalf("recent: %+v", c.Recent)
	}
	for _, c := range h.llm.calls {
		for _, l := range c.Recent {
			if strings.Contains(l.From, "Youssef") || strings.Contains(l.From, "Aisha") {
				t.Fatalf("account name sent: %+v", l)
			}
		}
	}

	// A second invitation for the same place doesn't open another order,
	// and nothing about it is shown.
	id = h.say(aisha, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "costa"}, text("Had ayez costa?"))
	if len(h.b.orders) != 1 || h.msg.reactions[id] != "" {
		t.Fatalf("second invitation: %d orders, %q", len(h.b.orders), h.msg.reactions[id])
	}

	if n := h.msg.typing.Load(); n != 0 {
		t.Fatalf("showed typing %d times for messages nobody sent to the bot", n)
	}

	// "Ordered" from Ouf, who started it, closes it without the model.
	calls := len(h.llm.calls)
	h.say(ouf, nil, text("Ordered"))
	if h.b.orders[0].Status != StatusClosed || len(h.llm.calls) != calls {
		t.Fatalf("close: %s, llm calls %d", h.b.orders[0].Status, len(h.llm.calls)-calls)
	}
}

// Reading every message, the bot never shows doubt about messages nobody
// sent to it: no 🤔, no "which order?".
func TestReadAllStaysQuiet(t *testing.T) {
	h := readAllHarness(t)
	h.open(ali)
	h.say(omar, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)
	sent := len(h.msg.sent)

	for _, in := range []*Interpretation{
		{Intent: IntentOrderChanges, Confident: false, Ops: []Op{{Op: OpAdd, Item: "pepsi"}}}, // unsure
		{Intent: IntentClose, Confident: true},                                                // not the initiator
		{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: OpAdd, Item: "pepsi"}}},  // which order?
	} {
		id := h.say(islam, in, text("7ad 3aiz 7aga?"))
		if r := h.msg.reactions[id]; r != "" {
			t.Fatalf("%s: reacted %q", in.Intent, r)
		}
	}
	if len(h.msg.sent) != sent {
		t.Fatalf("sent %d messages", len(h.msg.sent)-sent)
	}

	// Sent to the bot, doubt is still shown.
	id := h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: false}, mention)
	if h.msg.reactions[id] != ReactHuh {
		t.Fatalf("mention: %q", h.msg.reactions[id])
	}
}

// Without ReadAll, chatter never reaches the model and keeps no history.
func TestWithoutReadAllChatterStaysOut(t *testing.T) {
	h := newHarness(t)
	h.say(ali, nil, text("Had 3ayz costa ?"))
	h.open(islam)
	if len(h.llm.calls) != 1 || len(h.llm.calls[0].Recent) != 0 || len(h.b.recent) != 0 {
		t.Fatalf("calls %d, recent %+v", len(h.llm.calls), h.b.recent)
	}
}

// Normal messages, with orders open, never get text back: the bot only
// posts lists, summaries and splits for orders, errors and its intro.
func TestNormalMessagesGetNoText(t *testing.T) {
	for _, readAll := range []bool{true, false} {
		h := newHarness(t)
		h.config.ReadAll = readAll
		h.restart()
		h.open(ali)
		h.say(omar, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)
		h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, OrderRef: "Lamada",
			Ops: []Op{{Op: OpAdd, Item: "crispy zinger tortella", Qty: 1}}}, mention)
		sent, edits := len(h.msg.sent), len(h.msg.edits)

		for _, s := range []string{"ezayak", "3amlen eh ya gama3a?", "ok", "?", "Ordered", "😂😂", "ana gay kaman 10 da2aye2"} {
			h.say(islam, nil, text(s)) // the model answers none
		}
		for _, in := range []*Interpretation{
			{Intent: IntentOrderChanges, Confident: false, Ops: []Op{{Op: OpAdd, Item: "pepsi"}}}, // unsure
			{Intent: IntentClose, Confident: true, OrderRef: "Lamada"},                            // not the initiator
			{Intent: IntentSetTotal, Confident: true, OrderRef: "Lamada", Total: 100},             // not closed
		} {
			h.say(islam, in, text("add pepsi"))
		}
		h.say(islam, nil, func(m *Message) { m.Text, m.ImageID = "", "meme" }) // a photo that isn't a receipt

		if len(h.msg.sent) != sent || len(h.msg.edits) != edits {
			t.Fatalf("readAll=%v: sent %d, edited %d: %+v", readAll, len(h.msg.sent)-sent, len(h.msg.edits)-edits, h.msg.sent[sent:])
		}
	}
}

// A photo from someone in two orders is read before asking which order:
// anything but a receipt is ignored, with no question and no 🤔.
func TestPhotoThatIsNotAReceiptIsIgnored(t *testing.T) {
	h := newHarness(t)
	h.open(ali)
	h.say(omar, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)
	for _, ref := range []string{"Lamada", "Koshary"} {
		h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, OrderRef: ref,
			Ops: []Op{{Op: OpAdd, Item: "pepsi", Qty: 1}}}, mention)
	}
	sent := len(h.msg.sent)

	id := h.say(islam, nil, func(m *Message) { m.Text, m.ImageID = "", "meme" })
	if len(h.msg.sent) != sent || h.msg.reactions[id] != "" || h.llm.receipts != 1 {
		t.Fatalf("meme: sent %+v, reaction %q, read %d times", h.msg.sent[sent:], h.msg.reactions[id], h.llm.receipts)
	}

	h.llm.receipt = Receipt{IsReceipt: true}
	h.say(islam, nil, func(m *Message) { m.Text, m.ImageID = "", "jpeg" }) // a receipt
	if !strings.Contains(h.lastSent().text, "which order is this for?") {
		t.Fatalf("receipt: no question, sent %+v", h.msg.sent[sent:])
	}
}
