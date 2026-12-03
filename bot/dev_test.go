package bot

import (
	"strings"
	"testing"
)

// TestDevFlow runs docs/test-flow.md with the LLM's answers faked, as one
// real account playing everyone through "as <name>:".
func TestDevFlow(t *testing.T) {
	h := newHarness(t)
	h.b.dev = true
	me := Member{ID: "100", Name: "Abdallah"}
	as := func(text string, in *Interpretation) string {
		return h.say(me, in, func(m *Message) { m.Text = text; m.MentionsBot = strings.Contains(text, "@") })
	}

	as("as islam: @orderbot order from Lamada", &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada"})
	as("as islam: Lamada order: ...", list(lamada1()))
	l2 := list(lamada2())
	as("as david: Lamada order: ...", l2)
	as("as omar: Lamada order: ...", list(lamada3()))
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

	as("as marven: paid", nil)
	as("as amged: paid", nil)
	as("as amged: unpaid", nil)
	text := h.msg.edits[o.SplitMsgID]
	t.Log("\n" + text)
	if !strings.Contains(text, "✓ marven") || strings.Contains(text, "✓ amged") {
		t.Fatalf("payments:\n%s", text)
	}

	// Without dev mode, "as ..." is just text from the real sender.
	h.b.dev = false
	h.say(me, nil, func(m *Message) { m.Text = "as marven: unpaid" })
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "✓ marven") {
		t.Fatal("impersonation worked with dev mode off")
	}
}
