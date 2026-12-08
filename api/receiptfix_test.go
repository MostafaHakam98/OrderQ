package api

import (
	"strings"
	"testing"
	"time"
)

// The Gad receipt: two items nobody wrote, and fool 5alta 1x, not 3x.
func gadReceipt() Receipt {
	return Receipt{
		IsReceipt: true,
		Items: []ReceiptItem{
			{"Foul Sandwich", "", 2, 60},                      // R1
			{"Mixed Foul Sandwich", "", 1, 20},                // R2
			{"Foul with Hummus Sandwich", "", 1, 25},          // R3
			{"Shami Pommes Frites Fries Sandwich", "", 1, 30}, // R4
		},
		Total:      135,
		Candidates: []Candidate{{1, 1, true}, {2, 2, true}},
	}
}

func toBot(m *Message) { m.ReplyToBot = true }

// A receipt that doesn't match says what differs, and replies fixing the
// order match it again, without the photo, until the split is posted.
func TestReceiptMismatchFixedByReplies(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as aloush: Order Gad:\n2x foul ma5sos (aloush, yasser)\n3x fool 5alta (akram)", nil)
	h.sayAs("as aloush: khalas ordering", nil) // closed without the model
	o := h.b.orders[0]
	h.llm.receipt = gadReceipt()
	photo := h.sayAs("as aloush: receipt", nil, func(m *Message) { m.ImageID = "jpeg" })

	if h.msg.reactions[photo] != ReactHuh || o.Receipt == nil {
		t.Fatalf("mismatch not kept: %q", h.msg.reactions[photo])
	}
	msg := h.lastSent()
	for _, want := range []string{
		"On the receipt but not in the order:\n- 1x Foul with Hummus Sandwich\n- 1x Shami Pommes Frites Fries Sandwich\n",
		"In the order but not on the receipt:\n- 2x fool 5alta (akram): 3 in the order, 1 on the receipt\n",
		"Reply to this message to fix the order",
	} {
		if !strings.Contains(msg.text, want) {
			t.Fatalf("mismatch message lacks %q:\n%s", want, msg.text)
		}
	}

	// Akram fixes his line two hours later, replying to the message.
	h.now = h.now.Add(2 * time.Hour)
	calls, receipts := len(h.llm.calls), h.llm.receipts
	id := h.sayAs("as akram: mine was only 1", &Interpretation{Intent: IntentOrderChanges, Confident: true,
		Ops: []Op{{Op: OpSetQty, Item: "fool 5alta", Qty: 1}}}, replyTo(msg.id), toBot)
	if h.msg.reactions[id] != ReactOK {
		t.Fatalf("fix refused: %q %s", h.msg.reactions[id], h.why(id))
	}
	if m := h.llm.calls[calls].Orders[0].ReceiptMismatch; m == nil || len(m.OnlyOnReceipt) != 2 || len(m.OnlyInOrder) != 1 {
		t.Fatalf("model not told the mismatch: %+v", m)
	}
	msg2 := h.lastSent()
	if msg2.id == msg.id || strings.Contains(msg2.text, "In the order but not on the receipt") ||
		!strings.Contains(msg2.text, "- 1x Shami Pommes Frites Fries Sandwich") {
		t.Fatalf("after the first fix:\n%s", msg2.text)
	}

	// The rest, written with the receipt's names.
	id = h.sayAs("as akram: the hummus sandwich is abdelaziz's and the fries sandwich is gho's",
		&Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{
			{Op: OpAdd, Item: "Foul with Hummus Sandwich", Qty: 1, Names: names("abdelaziz")},
			{Op: OpAdd, Item: "Shami Pommes Frites Fries Sandwich", Qty: 1, Names: names("gho")},
		}}, replyTo(msg2.id), toBot)
	if h.msg.reactions[id] != ReactOK || o.Status != StatusSplit || o.Receipt != nil {
		t.Fatalf("not split: %s %q %s", o.Status, h.msg.reactions[id], h.why(id))
	}
	if h.llm.receipts != receipts || h.msg.reactions[photo] != ReactOK {
		t.Fatalf("photo read again (%d) or not marked: %q", h.llm.receipts-receipts, h.msg.reactions[photo])
	}
	want := map[string]int64{"aloush": 3000, "yasser": 3000, "akram": 2000, "abdelaziz": 2500, "gho": 3000}
	for _, s := range o.Shares {
		if want[strings.ToLower(s.Name)] != s.Amount {
			t.Fatalf("shares: %+v", o.Shares)
		}
	}
}

// Without a receipt to fix, a late reply from someone else still can't
// change a closed order.
func TestLateChangeWithoutReceiptRefused(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as aloush: Order Gad:\n3x fool 5alta (akram)", nil)
	h.sayAs("as aloush: khalas ordering", nil) // closed without the model
	h.now = h.now.Add(30 * time.Minute)
	id := h.sayAs("as akram: mine was only 1", &Interpretation{Intent: IntentOrderChanges, Confident: true,
		Ops: []Op{{Op: OpSetQty, Item: "fool 5alta", Qty: 1}}}, replyTo(h.b.orders[0].SummaryMsgID))
	if h.msg.reactions[id] != ReactHuh {
		t.Fatalf("late change applied: %q", h.msg.reactions[id])
	}
}
