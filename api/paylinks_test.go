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
	if !strings.Contains(rem, "Transfer to Abdallah Aloush\nPay here: "+link+"\nReact 👍") {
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
