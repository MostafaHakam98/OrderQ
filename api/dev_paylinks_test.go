//go:build dev

package api

import (
	"strings"
	"testing"
)

// TestDevFlowPayLinks replays the payment-link steps of docs/test-flow.md
// (8a, 16a, 21a, 33 and 37) with "as <name>:" on a chat that can mention, as
// on WhatsApp, with the doc's own messages.
func TestDevFlowPayLinks(t *testing.T) {
	h := newHarness(t)
	h.b.dev = true
	mn := &mentioner{fakeMessenger: h.msg}
	h.b.msg = mn
	me := Member{ID: "201000000100@s.whatsapp.net", Name: "Abdallah"}
	as := func(text string, in *Interpretation) string {
		return h.say(me, in, func(m *Message) { m.Text = text; m.MentionsBot = strings.Contains(text, "@bot") })
	}
	requestOpened := func() int { return len(h.b.requests) }

	as("as islam: @bot order from Lamada in an hour", &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada"})
	as("as islam: Lamada order:\n- 4x crispy zinger tortella(amged, islam)", list(lamada1()))

	// Step 8, 8a: your Instapay request, then your InstaPay share text.
	as("Instapay 50 please 🍩", nil)
	calls := len(h.llm.calls)
	id := as("https://ipn.eg/S/mennawaleedd/instapay/6InSj0\n\nClick the link to send money to\nmennawaleedd@instapay\nPowered by InstaPay", nil)
	myLink := "https://ipn.eg/S/mennawaleedd/instapay/6InSj0"
	if links, _ := h.st.PayLinks("g"); h.msg.reactions[id] != ReactSaved || links[me.ID] != myLink || len(h.llm.calls) != calls {
		t.Fatalf("8a: reaction %q, links %v, llm calls %d", h.msg.reactions[id], links, len(h.llm.calls)-calls)
	}

	// Step 16a: hakam's link in chatter is saved, and is not a request.
	id = as("as hakam: Gentle reminder ya shabab 🙏🏻\n\nInstapay me tuesday’s donuts 🍩\n\nhttps://ipn.eg/S/youssef.ouf99/instapay/7kwau3", nil)
	if links, _ := h.st.PayLinks("g"); h.msg.reactions[id] != ReactSaved || links["dev:hakam"] != "https://ipn.eg/S/youssef.ouf99/instapay/7kwau3" || requestOpened() != 1 {
		t.Fatalf("16a: reaction %q, links %v, requests %d", h.msg.reactions[id], links, requestOpened())
	}

	// Steps 19-21: islam closes, prices, total: the split has no link yet.
	as("as islam: khalas, I'm ordering now", &Interpretation{Intent: IntentClose, Confident: true})
	as("as islam: 1 is 85, 2 is 15, 3 is 80, 4 is 120, 5 is 110, 6 is 150", &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: []Price{
		{1, 85}, {2, 15}, {3, 80}, {4, 120}, {5, 110}, {6, 150}}})
	as("as islam: total 900 delivery 25", &Interpretation{Intent: IntentSetTotal, Confident: true, Total: 900, Delivery: 25})
	o := h.b.orders[0]
	if o.Status != StatusSplit || strings.Contains(h.lastSent().text, "Pay islam") || len(h.llm.next) != 0 {
		t.Fatalf("split: %s\n%s", o.Status, h.lastSent().text)
	}

	// Step 21a: islam's link after the split edits it in.
	islamLink := "https://ipn.eg/S/islam.lamada/instapay/Lm4d4X"
	id = as("as islam: "+islamLink+"\n\nClick the link to send money to\nislam.lamada@instapay\nPowered by InstaPay", nil)
	split := h.msg.edits[o.SplitMsgID]
	if h.msg.reactions[id] != ReactSaved || !strings.Contains(split, "Lamada split: total 900.00 EGP (delivery/tip 25.00, split equally)\nPay islam here: "+islamLink+"\nReact 👍") {
		t.Fatalf("21a: reaction %q, split:\n%s", h.msg.reactions[id], split)
	}

	// Step 33: the payment reminder lists islam's link (the only payee here);
	// the Instapay reminder carries yours.
	as("remind", nil)
	var pay, insta string
	for _, s := range h.msg.sent[len(h.msg.sent)-2:] {
		if strings.HasPrefix(s.text, "Payment reminder") {
			pay = s.text
		} else {
			insta = s.text
		}
	}
	if !strings.Contains(pay, "\nTransfer to islam\nPay here: "+islamLink+"\nReact 👍") || strings.Contains(pay, "hakam") {
		t.Fatalf("33 payment reminder:\n%s", pay)
	}
	if !strings.HasPrefix(insta, "@all Instapay reminder: 50.00 EGP to @201000000100.") || !strings.HasSuffix(insta, "\nPay here: "+myLink) {
		t.Fatalf("33 instapay reminder:\n%s", insta)
	}

	// Step 37: islam forgets his link; the next reminder has none.
	id = as("as islam: forget my link", nil)
	as("remind", nil)
	for _, s := range h.msg.sent[len(h.msg.sent)-2:] {
		if strings.HasPrefix(s.text, "Payment reminder") && strings.Contains(s.text, "Pay here") {
			t.Fatalf("37: link still shown:\n%s", s.text)
		}
	}
	if h.msg.reactions[id] != ReactOK {
		t.Fatalf("37: forget reaction %q", h.msg.reactions[id])
	}
}
