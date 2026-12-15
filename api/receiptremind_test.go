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
