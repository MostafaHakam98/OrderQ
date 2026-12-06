package api

import (
	"strings"
	"testing"
)

// TestDevFlow runs the Lamada part of docs/test-flow.md with the LLM's answers faked, as one
// real account playing everyone through "as <name>:".
func TestDevFlow(t *testing.T) {
	h := newHarness(t)
	h.b.dev = true
	me := Member{ID: "100", Name: "Abdallah"}
	as := func(text string, in *Interpretation) string {
		return h.say(me, in, func(m *Message) { m.Text = text; m.MentionsBot = strings.Contains(text, "@") })
	}

	as("as islam: @orderbot order from Lamada", &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada"})
	as("as islam: list 1", list(lamada1()))
	l2 := list(lamada2())
	as("as david: list 2", l2)
	as("as omar: list 3", list(lamada3()))
	as("as yasmina: add 1 pepsi for me", &Interpretation{Intent: IntentOrderChanges, Confident: true,
		Ops: []Op{{Op: "add", Item: "pepsi", Qty: 1}}})

	id := as("as david: close it", &Interpretation{Intent: IntentClose, Confident: true})
	if h.msg.reactions[id] != ReactHuh {
		t.Fatal("david closed islam's order")
	}
	as("as islam: close it, I'm ordering", &Interpretation{Intent: IntentClose, Confident: true})
	summary := h.msg.sent[len(h.msg.sent)-1].text
	t.Log("\n" + summary)
	if !strings.Contains(summary, "(6 people)") || !strings.Contains(summary, "sauce gebna 2→1 (by david)") || !strings.Contains(summary, "10. 1x pepsi (yasmina)") {
		t.Fatalf("summary:\n%s", summary)
	}

	as("as islam: 1 is 85, 2 is 15, ...", &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: []Price{
		{1, 85}, {2, 15}, {3, 80}, {4, 120}, {5, 110}, {6, 150}, {7, 90}, {8, 10}, {9, 100}, {10, 20}}})
	as("as islam: total 1150 delivery 25", &Interpretation{Intent: IntentSetTotal, Confident: true, Total: 1150, Delivery: 25})
	o := h.b.orders[0]
	if o.Status != StatusSplit {
		t.Fatal("not split")
	}
	t.Log("\n" + h.msg.sent[len(h.msg.sent)-1].text)

	want := map[string]int64{"amged": 18718, "islam": 20332, "yasmina": 11182, "marven": 25178, "david": 28408, "Omar": 11182}
	for _, s := range o.Shares {
		if want[s.Name] != s.Amount {
			t.Errorf("%s: %s, want %s", s.Name, egp(s.Amount), egp(want[s.Name]))
		}
	}

	// islam started the order and paid the restaurant: already paid, and an
	// "unpaid" from them changes nothing.
	for _, s := range o.Shares {
		if (s.Name == "islam") != s.Paid {
			t.Fatalf("after the split only islam is paid: %+v", s)
		}
	}
	as("as islam: unpaid", nil)
	if !strings.Contains(h.msg.edits[o.SplitMsgID]+h.msg.sent[len(h.msg.sent)-1].text, "✓ islam") {
		t.Fatal("initiator marked unpaid")
	}

	as("as marven: paid", nil)
	as("as amged: paid", nil)
	as("as amged: unpaid", nil)
	text := h.msg.edits[o.SplitMsgID]
	t.Log("\n" + text)
	if !strings.Contains(text, "✓ marven") || !strings.Contains(text, "✓ islam") || strings.Contains(text, "✓ amged") {
		t.Fatalf("payments:\n%s", text)
	}

	// "remind" sends this chat's reminder now: unpaid people with amounts, not
	// marven (paid), and the daily schedule is untouched.
	next := h.b.nextReminder
	as("as islam: remind", nil)
	rem := h.msg.sent[len(h.msg.sent)-1]
	t.Log("\n" + rem.text)
	if rem.chat != "g" || !strings.HasPrefix(rem.text, "Payment reminder") || !strings.Contains(rem.text, "amged:\n• 187.18 to islam (Lamada)\n\nyasmina:\n• 111.82 to islam (Lamada)") || strings.Contains(rem.text, "marven") {
		t.Fatalf("reminder:\n%s", rem.text)
	}
	if h.b.nextReminder != next {
		t.Fatal("remind changed the daily schedule")
	}
	// Instapay requests in this chat are reminded too, and a 👍 on that
	// reminder from the sender closes the request.
	h.say(me, nil, func(m *Message) { m.Text = "Instapay 50 please 🍩" })
	as("remind", nil)
	rem = h.msg.sent[len(h.msg.sent)-1]
	if !strings.HasPrefix(rem.text, "@all Instapay reminder: 50.00 EGP to Abdallah") || len(h.b.requests) != 1 || !h.b.requests[0].NextAt.After(h.now) {
		t.Fatalf("instapay via remind:\n%s", rem.text)
	}
	h.react(me, rem.id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("👍 on the remind reminder didn't close the request")
	}

	// A chat where nobody owes gets told so.
	h.say(me, nil, func(m *Message) { m.ChatID = "other"; m.Text = "remind" })
	if rem := h.msg.sent[len(h.msg.sent)-1]; rem.chat != "other" || !strings.HasPrefix(rem.text, "Nobody owes") {
		t.Fatalf("empty chat: %+v", rem)
	}

	// Without dev mode, "as ..." is just text from the real sender.
	h.b.dev = false
	h.say(me, nil, func(m *Message) { m.Text = "as marven: unpaid" })
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "✓ marven") {
		t.Fatal("impersonation worked with dev mode off")
	}
	sent := len(h.msg.sent)
	h.say(me, nil, func(m *Message) { m.Text = "remind" })
	if len(h.msg.sent) != sent {
		t.Fatal("remind worked with dev mode off")
	}
}
