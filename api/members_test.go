package api

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// rosterChat is a chat that can mention people and list a group's members
// (like WhatsApp).
type rosterChat struct {
	*mentioner
	members []Member
	listed  int
}

func (r *rosterChat) Members(_ context.Context, _ string) ([]Member, error) {
	r.listed++
	return r.members, nil
}

var (
	aloush = Member{ID: "201000000001@s.whatsapp.net", Name: "Abdallah Aloush"}
	sara   = Member{ID: "201000000002@s.whatsapp.net", Name: "Sara Nabil"}
	quiet  = Member{ID: "201000000003@s.whatsapp.net"} // in the group, name unknown
)

// splitOrder opens an order by aloush with lines for the written names,
// prices every line at 100 and splits it (total 100 per line, no delivery).
func (h *harness) splitOrder(lines ...ItemLine) *Order {
	h.t.Helper()
	h.say(aloush, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	h.say(aloush, &Interpretation{Intent: IntentOrderList, Confident: true, Lines: lines}, mention)
	h.say(aloush, &Interpretation{Intent: IntentClose, Confident: true}, mention)
	var prices []Price
	for i := range lines {
		prices = append(prices, Price{Line: i + 1, UnitPrice: 100})
	}
	h.say(aloush, &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: prices}, mention)
	h.say(aloush, &Interpretation{Intent: IntentSetTotal, Confident: true, Total: float64(100 * len(lines))}, mention)
	o := h.b.orders[len(h.b.orders)-1]
	if o.Status != StatusSplit {
		h.t.Fatalf("order not split: %s", o.Status)
	}
	return o
}

// The bot loads the group's members on its first message there, so written
// names match people who never spoke, and the payment reminder mentions
// everyone it can; names it can't match stay as written.
func TestReminderMentionsGroupMembers(t *testing.T) {
	h := newHarness(t)
	rc := &rosterChat{mentioner: &mentioner{fakeMessenger: h.msg}, members: []Member{aloush, sara, quiet}}
	h.b.msg = rc
	h.splitOrder(
		ItemLine{Item: "latte", Qty: 1, Names: names("aloush")},
		ItemLine{Item: "mocha", Qty: 1, Names: names("sara")},
		ItemLine{Item: "tea", Qty: 1, Names: names("karim")},
	)
	if rc.listed != 1 {
		t.Fatalf("members listed %d times, want once", rc.listed)
	}

	h.b.remindChat(context.Background(), "g")
	rem := h.lastSent()
	if !strings.HasPrefix(rem.text, "Payment reminder") ||
		rem.text != "Payment reminder: Costa\n• @201000000002: 100.00\n• karim: 100.00\n\nTransfer to Abdallah Aloush\nReact 👍 here after you pay." {
		t.Fatalf("reminder:\n%s", rem.text)
	}
	if !slices.Equal(rc.ids, []string{sara.ID}) || rc.all {
		t.Fatalf("mentioned %v (all %v), want only sara", rc.ids, rc.all)
	}

}

// A name written in a share that matched nobody at split time is linked when
// it matches someone by reminder time, and then mentioned.
func TestReminderLinksLaterNames(t *testing.T) {
	h := newHarness(t)
	mn := &mentioner{fakeMessenger: h.msg}
	h.b.msg = mn
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("sara")})
	if o.Shares[0].AccountID != "" {
		t.Fatal("sara matched before she was known")
	}
	h.say(sara, nil, text("hi")) // sara speaks: now known
	h.b.remindChat(context.Background(), "g")
	if !strings.Contains(h.lastSent().text, "• @201000000002: 100.00\n") || !slices.Equal(mn.ids, []string{sara.ID}) {
		t.Fatalf("reminder %q, ids %v", h.lastSent().text, mn.ids)
	}
}

// Someone else's last name written by another person matches nobody: only
// full names, first names and usernames match other people.
func TestOthersLastNameDoesNotMatch(t *testing.T) {
	h := newHarness(t)
	mn := &mentioner{fakeMessenger: h.msg}
	h.b.msg = mn
	h.say(sara, nil, text("hi"))
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("nabil")})
	if o.Shares[0].AccountID != "" {
		t.Fatal("aloush wrote nabil and it matched sara by her last name")
	}
	h.b.remindChat(context.Background(), "g")
	if !strings.Contains(h.lastSent().text, "• nabil: 100.00\n") || len(mn.ids) != 0 {
		t.Fatalf("reminder %q, ids %v", h.lastSent().text, mn.ids)
	}
	if links, _ := h.st.NameLinks("g"); len(links) != 0 {
		t.Fatalf("links stored: %v", links)
	}
}

// Without mentions (plain chats), the reminder reads as before: @username or
// the written name.
func TestReminderWithoutMentions(t *testing.T) {
	h := newHarness(t)
	h.say(islam, nil, text("hi"))
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("islam")}, ItemLine{Item: "tea", Qty: 1, Names: names("karim")})
	h.b.remindChat(context.Background(), "g")
	if rem := h.lastSent().text; !strings.Contains(rem, "• @islam_a: 100.00\n") || !strings.Contains(rem, "• karim: 100.00\n") {
		t.Fatalf("reminder:\n%s", rem)
	}
}

// Abdallah Aloush writing "aloush" (one of his own names) in an order means
// himself: the name is stored as his, so it matches later, even after a
// restart (when the bot no longer knows the members it saw).
func TestOwnNameLearned(t *testing.T) {
	h := newHarness(t)
	h.say(sara, nil, text("hi"))
	h.splitOrder(ItemLine{Item: "latte", Qty: 2, Names: names("aloush")}, ItemLine{Item: "tea", Qty: 1, Names: names("nabil")})
	links, _ := h.st.NameLinks("g")
	if links["aloush"] != aloush.ID {
		t.Fatalf("aloush not linked to Abdallah Aloush: %v", links)
	}
	if _, ok := links["nabil"]; ok {
		t.Fatal("aloush wrote nabil (sara's name), and it was stored as his")
	}
	for _, s := range h.b.orders[0].Shares {
		if s.Name == "aloush" && (s.AccountID != aloush.ID || !s.Paid) {
			t.Fatalf("aloush's share isn't his (initiator, so paid): %+v", s)
		}
	}
}

// A name the sender writes that is also another member's first name stays
// unlinked: the two would compete for it.
func TestOwnNameAmbiguous(t *testing.T) {
	h := newHarness(t)
	h.say(Member{ID: "9", Name: "Aloush Hassan"}, nil, text("hi"))
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("aloush")})
	if links, _ := h.st.NameLinks("g"); links["aloush"] != "" {
		t.Fatalf("ambiguous name linked: %v", links)
	}
}

// A written name linked to someone after the split gives them two shares of
// that order: the reminder shows one line with what they owe on it, and
// their 👍 pays both.
func TestTwoSharesOfOnePerson(t *testing.T) {
	h := newHarness(t)
	h.b.msg = &mentioner{fakeMessenger: h.msg}
	h.say(sara, nil, text("hi"))
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("sara")}, ItemLine{Item: "tea", Qty: 1, Names: names("soso")})
	h.say(sara, &Interpretation{Intent: IntentIdentity, Confident: true, Identity: "soso"}, mention)

	h.b.remindChat(context.Background(), "g")
	rem := h.lastSent()
	if !strings.Contains(rem.text, "• @201000000002: 200.00\n\nTransfer to Abdallah Aloush\n") || strings.Contains(rem.text, "soso") {
		t.Fatalf("reminder:\n%s", rem.text)
	}
	h.react(sara, rem.id, ReactOK)
	if split := h.msg.edits[o.SplitMsgID]; !strings.Contains(split, "✓ sara: 100.00 (paid)") || !strings.Contains(split, "✓ soso: 100.00 (paid)") {
		t.Fatalf("split:\n%s", split)
	}
}

// A 👍 that comes without the profile name (as reactions sometimes do) still
// matches the written name, by the name the member list has for them.
func TestThumbsUpWithoutName(t *testing.T) {
	h := newHarness(t)
	gawad := Member{ID: "117248412925969@lid", Name: "Gawad"}
	h.b.msg = &rosterChat{mentioner: &mentioner{fakeMessenger: h.msg}, members: []Member{aloush, gawad}}
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("gawad")})
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: Member{ID: gawad.ID}, Emoji: "👍🏽", Added: true})
	if s := o.Shares[0]; !s.Paid || s.AccountID != gawad.ID {
		t.Fatalf("share: %+v", s)
	}
}
