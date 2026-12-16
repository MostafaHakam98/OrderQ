package api

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A closed order without a receipt: its initiator is reminded privately two
// hours after closing, again with the payment reminder, and not once it's priced.
func TestReceiptReminder(t *testing.T) {
	h := newHarness(t)
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada", CloseInMinutes: 30}, mention)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	o := h.b.orders[0]
	h.now = h.now.Add(30*time.Minute + closeGrace)
	h.b.Tick(context.Background())
	if o.Status != StatusClosed {
		t.Fatal("not closed")
	}

	h.now = o.ClosedAt.Add(receiptWait - time.Minute)
	h.b.Tick(context.Background())
	if got := h.privateTo(islam.ID); len(got) != 0 {
		t.Fatalf("reminded too early: %q", got)
	}
	h.now = o.ClosedAt.Add(receiptWait)
	h.b.Tick(context.Background())
	h.b.Tick(context.Background())
	got := h.privateTo(islam.ID)
	if len(got) != 1 || !strings.Contains(got[0], "Lamada order you closed has no receipt yet") {
		t.Fatalf("after two hours: %q", got)
	}
	for _, s := range h.msg.sent {
		if s.chat == "g" && strings.Contains(s.text, "no receipt yet") {
			t.Fatalf("receipt reminder in the group: %q", s.text)
		}
	}

	// Again the next day, and kept across a restart.
	h.restart()
	o = h.b.orders[0]
	h.tickUntil(h.now.Add(30 * time.Hour))
	if got := h.privateTo(islam.ID); len(got) != 2 {
		t.Fatalf("next day: %q", got)
	}

	// Priced: no more reminders.
	h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}}, Total: 30, Delivery: 10})
	if o.Status != StatusSplit {
		t.Fatal("not split")
	}
	h.tickUntil(h.now.Add(72 * time.Hour))
	if got := h.privateTo(islam.ID); len(got) != 2 {
		t.Fatalf("reminded after the split: %q", got)
	}
}

// An order only its initiator ordered in (their own lines, or written with
// their name) is done at the cutoff: no receipt, no split, no reminders, and
// deleted like any settled order.
func TestOnlyInitiatorOrdered(t *testing.T) {
	h := newHarness(t)
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada", CloseInMinutes: 30}, mention)
	h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}, {Op: "add", Item: "fries", Names: names("islam")}}})
	o := h.b.orders[0]
	h.now = h.now.Add(30*time.Minute + closeGrace)
	h.b.Tick(context.Background())
	// Its list goes to Islam privately, not to the group.
	if got := h.privateTo(islam.ID); o.Status != StatusDone || len(got) != 1 ||
		got[0] != "Your Lamada order closed with only your items, so there's nothing to split:\n1. 1x pepsi (Islam Ahmed)\n2. 1x fries (islam)" {
		t.Fatalf("status %s, private %q", o.Status, got)
	}
	for _, s := range h.msg.sent {
		if s.chat == "g" && strings.Contains(s.text, "order closed") {
			t.Fatalf("summary posted in the group:\n%s", s.text)
		}
	}

	id := h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}, {2, 30}}, Total: 50})
	if o.Status != StatusDone || h.msg.reactions[id] == ReactOK {
		t.Fatalf("total taken: status %s, reaction %q", o.Status, h.msg.reactions[id])
	}
	sent := len(h.msg.sent)
	h.tickUntil(o.ClosedAt.Add(settledFor - time.Hour))
	if len(h.privateTo(islam.ID)) != 1 || len(h.msg.sent) != sent || len(h.b.orders) != 1 {
		t.Fatalf("after closing: private %q, %d sent, %d orders", h.privateTo(islam.ID), len(h.msg.sent)-sent, len(h.b.orders))
	}
	h.tickUntil(o.ClosedAt.Add(settledFor + time.Hour))
	if len(h.b.orders) != 0 {
		t.Fatal("not deleted once settled")
	}
}

// Closing it themselves ("🔒") is the same.
func TestOnlyInitiatorClosesOwnOrder(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	h.say(islam, nil, text("🔒"))
	if o := h.b.orders[0]; o.Status != StatusDone {
		t.Fatalf("status %s", o.Status)
	}
}
