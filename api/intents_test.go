package api

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// why asks the bot why it reacted 🤔 to msgID, as people do: "?" in reply.
func (h *harness) why(msgID string) string {
	sent := len(h.msg.sent)
	h.say(ali, nil, replyTo(msgID), text("?"))
	if len(h.msg.sent) == sent {
		return ""
	}
	return h.lastSent().text
}

func changes(ops ...Op) *Interpretation {
	return &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: ops}
}

// The initiator renames and merges lines before the split; the summary
// shows it, and prices follow the line.
func TestRenameAndMerge(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, changes(Op{Op: "add", Item: "pepsi", Qty: 1}))
	h.say(omar, changes(Op{Op: "add", Item: "pepsi cola", Qty: 2}))
	h.say(marv, changes(Op{Op: "add", Item: "frise", Qty: 1}))

	// Only the initiator.
	id := h.say(ali, &Interpretation{Intent: IntentRename, Confident: true, RenameLine: 3, RenameTo: "fries"})
	if h.msg.reactions[id] != ReactHuh || !strings.Contains(h.why(id), "Only Islam Ahmed") {
		t.Fatal("a non-initiator renamed a line")
	}

	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	summary := h.lastSent()
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: []Price{{Line: 3, UnitPrice: 30}}})
	id = h.say(islam, &Interpretation{Intent: IntentRename, Confident: true, RenameLine: 3, RenameTo: "Fries"})
	if h.msg.reactions[id] != ReactOK || !strings.Contains(h.msg.edits[summary.id], "3. 1x Fries (Marven Fawzy)") {
		t.Fatalf("rename: %q\n%s", h.msg.reactions[id], h.msg.edits[summary.id])
	}
	id = h.say(islam, &Interpretation{Intent: IntentMerge, Confident: true, MergeFrom: 2, MergeInto: 1})
	if h.msg.reactions[id] != ReactOK || !strings.Contains(h.msg.edits[summary.id], "1. 3x pepsi (Ali; Omar)") {
		t.Fatalf("merge: %q\n%s", h.msg.reactions[id], h.msg.edits[summary.id])
	}
	id = h.say(islam, &Interpretation{Intent: IntentMerge, Confident: true, MergeFrom: 7, MergeInto: 1})
	if h.msg.reactions[id] != ReactHuh {
		t.Fatal("merged a line that doesn't exist")
	}

	// The renamed line kept its price: only pepsi is missing.
	id = h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Total: 90})
	if !strings.Contains(h.why(id), "missing for lines 1") {
		t.Fatalf("after rename: %q", h.why(id))
	}
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: []Price{{Line: 1, UnitPrice: 20}}, Total: 90})
	if !strings.HasPrefix(h.lastSent().text, "Lamada split: total 90.00") {
		t.Fatalf("no split:\n%s", h.lastSent().text)
	}

	// After the split, lines can't change.
	id = h.say(islam, &Interpretation{Intent: IntentRename, Confident: true, RenameLine: 1, RenameTo: "cola"}, mention)
	if h.msg.reactions[id] != ReactHuh || strings.Contains(h.msg.edits[summary.id], "cola") {
		t.Fatal("renamed after the split")
	}
}

// "I'm X" links the name X to the sender, so their 👍 pays X's share.
func TestIdentity(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, list([]ItemLine{{Item: "latte", Qty: 1, Names: names("Abu Ali")}, {Item: "tea", Qty: 1, Names: names("islam")}}))
	id := h.say(ali, &Interpretation{Intent: IntentIdentity, Confident: true, Identity: " abu  ALI "}, mention)
	if h.msg.reactions[id] != ReactOK {
		t.Fatalf("identity: %q", h.msg.reactions[id])
	}
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 50}, {2, 50}}, Total: 100})
	o := h.b.orders[0]
	h.react(ali, o.SplitMsgID, ReactOK)
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "✓ Abu Ali: 50.00 (paid)") {
		t.Fatalf("Ali's 👍 didn't pay Abu Ali's share:\n%s", h.msg.edits[o.SplitMsgID])
	}
}

type failingLLM struct{ fakeLLM }

func (f *failingLLM) Interpret(context.Context, Context) (Interpretation, error) {
	return Interpretation{}, errors.New("503")
}

// When the model can't be reached, nothing changes, the sender sees 🤔, and
// "?" says why.
func TestModelUnavailable(t *testing.T) {
	h := newHarness(t)
	h.b.llm = &failingLLM{}
	id := h.say(islam, nil, mention, text("@orderbot order from Lamada"))
	if h.msg.reactions[id] != ReactHuh || len(h.b.orders) != 0 || !strings.Contains(h.why(id), "couldn't reach the language model") {
		t.Fatalf("reaction %q, %d orders", h.msg.reactions[id], len(h.b.orders))
	}
	id = h.say(islam, nil, text("Lamada order:\n- 1x latte (islam)\n- 1x tea (ali)"))
	if h.msg.reactions[id] != ReactHuh || len(h.b.orders) != 0 {
		t.Fatalf("list: reaction %q, %d orders", h.msg.reactions[id], len(h.b.orders))
	}
}

// The initiator's 👍 on a share written under a name that fit two people
// makes it theirs, and so paid: the split shows it and a restart keeps it.
func TestInitiatorClaimsShare(t *testing.T) {
	h := newHarness(t)
	aliH, aliS := Member{ID: "20", Name: "Ali Hassan"}, Member{ID: "21", Name: "Ali Said"}
	h.say(aliS, nil, text("hi"))
	h.say(aliH, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	h.say(aliH, list([]ItemLine{{Item: "latte", Qty: 1, Names: names("ali")}, {Item: "tea", Qty: 1, Names: names("omar")}}))
	h.say(aliH, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(aliH, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 50}, {2, 50}}, Total: 100})
	o := h.b.orders[0]
	if !strings.Contains(h.lastSent().text, "• ali: 50.00") {
		t.Fatalf("split:\n%s", h.lastSent().text)
	}
	h.react(aliH, o.SplitMsgID, ReactOK)
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "✓ ali: 50.00 (paid)") {
		t.Fatalf("split not updated:\n%s", h.msg.edits[o.SplitMsgID])
	}
	h.restart()
	if s := h.b.orders[0].Shares[0]; !s.Paid || s.AccountID != aliH.ID {
		t.Fatalf("after restart: %+v", s)
	}
}
