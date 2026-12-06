package api

import (
	"strings"
	"testing"
)

// Everyone sends just their own items; the bot keeps one list everyone sees.
func TestEachSendsTheirOwnItems(t *testing.T) {
	h := newHarness(t)
	h.sayAs("as hakam: Order baraka cutoff 2pm", nil)
	o := h.b.orders[0]
	if o.ListMsgID != "" {
		t.Fatal("list posted for an empty order")
	}

	add := func(who, item string) string {
		return h.sayAs("as "+who+": 1x "+item, &Interpretation{Intent: IntentOrderChanges, Confident: true,
			Ops: []Op{{Op: OpAdd, Item: item, Qty: 1}}})
	}
	add("hakam", "3 strips spicy")
	listID := o.ListMsgID
	if listID == "" || !strings.Contains(h.lastSent().text, "- 1x 3 strips spicy (hakam)") {
		t.Fatalf("no list after the first item: %+v", h.msg.sent)
	}
	add("hussein", "5 strips spicy")
	// Someone's items read as a one-line list: the others' lines stay.
	h.sayAs("as amged: 1x ranch sauce", list([]ItemLine{{Item: "ranch sauce", Qty: 1}}))
	if len(o.Lines) != 3 || o.ListMsgID != listID || !strings.Contains(h.msg.edits[listID], "- 1x ranch sauce (amged)") {
		t.Fatalf("lines %d, list %q:\n%s", len(o.Lines), o.ListMsgID, h.msg.edits[listID])
	}

	// WhatsApp can't edit a message after 15 minutes: the next change posts a new list.
	h.now = h.now.Add(listEditable)
	sent := len(h.msg.sent)
	add("peter", "sweet chili sauce")
	if o.ListMsgID == listID || len(h.msg.sent) != sent+1 {
		t.Fatalf("no fresh list after %s", listEditable)
	}

	// "list" shows it again.
	sent = len(h.msg.sent)
	h.sayAs("as david: list?", nil)
	if len(h.msg.sent) != sent+1 || !strings.HasPrefix(h.lastSent().text, "Order baraka cutoff 14:00\n") {
		t.Fatalf("list on request: %+v", h.lastSent())
	}

	// Someone copies the bot's list and adds themselves: read as a list, nothing doubled.
	h.llm.fn = fakeListReader
	copied := h.lastSent().text
	copied = strings.Replace(copied, "\n\n"+listFooter, "\n- 1x 3eish (omar)\n\n"+listFooter, 1)
	id := h.sayAs("as omar: "+copied, nil)
	if h.msg.reactions[id] != ReactOK || len(o.combined()) != 5 {
		t.Fatalf("copied list: %q, lines %+v", h.msg.reactions[id], o.combined())
	}

	// Closing posts the summary; the list isn't edited any more.
	edits := len(h.msg.edits)
	h.sayAs("as hakam: 🔒", nil)
	if !strings.HasPrefix(h.lastSent().text, "baraka order closed (5 people)") || len(h.msg.edits) != edits {
		t.Fatalf("close: %q", h.lastSent().text)
	}
}

// With two orders open, a reply to anyone's items, or to the bot's list (an
// older one too), goes to that order.
func TestReplyToAnyMessageOfTheOrder(t *testing.T) {
	h := newHarness(t)
	h.sayAs("as hakam: Order baraka cutoff 2pm", nil)
	h.sayAs("as amged: Order lamada cutoff 2pm", nil)
	baraka, lamada := h.b.orders[0], h.b.orders[1]
	add := func(who, item string, opts ...func(*Message)) string {
		return h.sayAs("as "+who+": 1x "+item, &Interpretation{Intent: IntentOrderChanges, Confident: true,
			Ops: []Op{{Op: OpAdd, Item: item, Qty: 1}}}, opts...)
	}

	hakams := add("hakam", "3 strips spicy", replyTo(baraka.StartMsgID))
	add("hussein", "ranch sauce", replyTo(hakams)) // a reply to Hakam's items
	add("amged", "zinger tortella", replyTo(lamada.StartMsgID))
	firstList := baraka.ListMsgID
	h.now = h.now.Add(listEditable)
	add("peter", "sweet chili", replyTo(firstList)) // posts a fresh list
	add("omar", "3eish", replyTo(firstList))        // the older list still counts

	if len(baraka.Lines) != 4 || len(lamada.Lines) != 1 || baraka.ListMsgID == firstList {
		t.Fatalf("baraka %d lines, lamada %d", len(baraka.Lines), len(lamada.Lines))
	}
	if q := h.msg.sent; strings.Contains(q[len(q)-1].text, "which order") {
		t.Fatal("asked which order")
	}
}

// Opened by a mention, a cutoff the model gives as "2pm" is understood.
func TestMentionOpenWithCutoff(t *testing.T) {
	h := newHarness(t)
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "baraka", Cutoff: "2pm"},
		mention, text("@orderbot order from baraka, cutoff 2pm"))
	if o := h.b.orders[0]; o.ClosesAt.In(h.b.loc).Format("15:04") != "14:00" {
		t.Fatalf("closes %s", o.ClosesAt)
	}
	h.say(ali, nil, func(m *Message) { m.ChatID, m.Private, m.Text = "ali", true, "hi" })
	if help := h.lastSent().text; !strings.Contains(help, `1. Start by mentioning me: "@orderbot order from baraka, cutoff 2pm"`) {
		t.Fatalf("help:\n%s", help)
	}
}
