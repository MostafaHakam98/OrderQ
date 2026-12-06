package api

import (
	"context"
	"strings"
	"testing"
)

// The two messages people actually send: a reminder with a link, and
// InstaPay's own share text.
const (
	ouf   = "Gentle reminder ya shabab 🙏🏻\n\nInstapay me tuesday’s donuts 🍩 \n\nhttps://ipn.eg/S/youssef.ouf99/instapay/7kwau3"
	menna = "https://ipn.eg/S/mennawaleedd/instapay/6InSj0\n \nClick the link to send money to \nmennawaleedd@instapay \nPowered by InstaPay"
)

func TestFindPayLink(t *testing.T) {
	for in, want := range map[string]string{
		ouf:                                  "https://ipn.eg/S/youssef.ouf99/instapay/7kwau3",
		menna:                                "https://ipn.eg/S/mennawaleedd/instapay/6InSj0",
		"pay me: ipn.eg/S/ali_1/instapay/x9": "https://ipn.eg/S/ali_1/instapay/x9",
		"mennawaleedd@instapay":              "", // addresses aren't kept, only links
		"call me 01001234567":                "",
		"https://example.com/S/a/instapay/b": "",
	} {
		if got := findPayLink(in); got != want {
			t.Errorf("findPayLink(%q) = %q, want %q", in, got, want)
		}
	}
}

// A link is saved as the sender's (💳), without the LLM, and shown where they
// are owed money: the split (edited right away if already posted) and the
// payment reminder.
func TestPayLinkSavedAndShown(t *testing.T) {
	h := newHarness(t)
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("sara")})
	split := h.msg.sent[len(h.msg.sent)-1].text
	if strings.Contains(split, "Pay ") {
		t.Fatalf("split shows a link before any was sent:\n%s", split)
	}

	calls := len(h.llm.calls)
	id := h.say(aloush, nil, text(ouf))
	if h.msg.reactions[id] != ReactSaved || len(h.llm.calls) != calls {
		t.Fatalf("reaction %q, llm calls %d", h.msg.reactions[id], len(h.llm.calls)-calls)
	}
	link := "https://ipn.eg/S/youssef.ouf99/instapay/7kwau3"
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "Pay Abdallah Aloush here: "+link) {
		t.Fatalf("split not updated:\n%s", h.msg.edits[o.SplitMsgID])
	}

	h.b.remindChat(context.Background(), "g")
	rem := h.lastSent().text
	t.Log("\n" + rem)
	if !strings.Contains(rem, "Pay here:\n• Abdallah Aloush: "+link+"\n") {
		t.Fatalf("reminder:\n%s", rem)
	}

	// A new link replaces it; "forget my link" removes it.
	h.say(aloush, nil, text(menna))
	if links, _ := h.st.PayLinks("g"); links[aloush.ID] != "https://ipn.eg/S/mennawaleedd/instapay/6InSj0" {
		t.Fatalf("links: %v", links)
	}
	id = h.say(aloush, nil, text("Forget my link"))
	if links, _ := h.st.PayLinks("g"); len(links) != 0 || h.msg.reactions[id] != ReactOK {
		t.Fatalf("links after forget: %v, reaction %q", links, h.msg.reactions[id])
	}
	h.b.remindChat(context.Background(), "g")
	if strings.Contains(h.lastSent().text, "Pay here") {
		t.Fatalf("reminder still has a link:\n%s", h.lastSent().text)
	}
}

// "mennawaleedd@instapay" is not a mention: InstaPay's share text is the
// sender's link.
func TestPayLinkShareTextIsSenders(t *testing.T) {
	h := newHarness(t)
	id := h.say(sara, nil, text(menna))
	links, _ := h.st.PayLinks("g")
	if h.msg.reactions[id] != ReactSaved || links[sara.ID] == "" {
		t.Fatalf("reaction %q, links %v", h.msg.reactions[id], links)
	}
}

// A link with a mention is the mentioned person's.
func TestPayLinkForMentioned(t *testing.T) {
	h := newHarness(t)
	h.say(sara, nil, text("hi"))
	h.say(aloush, nil, text("@201000000002 link: https://ipn.eg/S/sara/instapay/aa1"), func(m *Message) {
		m.Mentions = []Member{{ID: sara.ID}}
	})
	if links, _ := h.st.PayLinks("g"); links[sara.ID] != "https://ipn.eg/S/sara/instapay/aa1" || links[aloush.ID] != "" {
		t.Fatalf("links: %v", links)
	}
}

// An Instapay request with a link is a request too: the link's digits aren't
// the amount, and its reminders carry the link.
func TestInstapayRequestWithLink(t *testing.T) {
	h := newHarness(t)
	id := h.say(aloush, nil, text("Instapay 75 https://ipn.eg/S/youssef.ouf99/instapay/7kwau3"))
	if len(h.b.requests) != 1 || h.b.requests[0].Amount != 7500 || h.msg.reactions[id] != ReactSaved {
		t.Fatalf("requests %+v, reaction %q", h.b.requests, h.msg.reactions[id])
	}
	h.say(sara, nil, text("Instapay https://ipn.eg/S/sara99/instapay/b2"))
	if r := h.b.requests[1]; r.Amount != 0 {
		t.Fatalf("amount read from the link: %d", r.Amount)
	}
	h.b.remindRequestsNow(context.Background(), "g")
	if rems := h.reminders(); len(rems) != 2 || !strings.HasSuffix(rems[0].text, "\nPay here: https://ipn.eg/S/youssef.ouf99/instapay/7kwau3") {
		t.Fatalf("reminders: %+v", rems)
	}
}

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
	t.Log("\n" + split)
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
	t.Log("\n" + pay + "\n\n" + insta)
	if !strings.Contains(pay, "\nPay here:\n• islam: "+islamLink+"\n\nReact 👍") || strings.Contains(pay, "hakam") {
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
