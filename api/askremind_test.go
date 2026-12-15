package api

import (
	"strings"
	"testing"
	"time"
)

// privately sends text to the bot from m's own chat.
func privately(text string) func(*Message) {
	return func(m *Message) { m.ChatID, m.Private, m.Text = "dm:"+m.From.ID, true, text }
}

// groupReminders is the payment reminders posted in the group.
func (h *harness) groupReminders() []string {
	var out []string
	for _, s := range h.msg.sent {
		if s.chat == "g" && strings.HasPrefix(s.text, "Payment reminder:") {
			out = append(out, s.text)
		}
	}
	return out
}

// "remind" sent privately by a group member posts the group's payment
// reminders, at most once an hour, and tells them privately.
func TestAskRemindByInitiator(t *testing.T) {
	h := newHarness(t)
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	scheduled := h.b.nextReminder

	h.say(aloush, nil, privately("Remind!"))
	rems := h.groupReminders()
	if len(rems) != 1 || !strings.Contains(rems[0], "• omar: 100.00") {
		t.Fatalf("group reminders: %q", rems)
	}
	if got := h.privateTo("dm:" + aloush.ID); len(got) != 1 || got[0] != "📣 Reminded the group: Costa (1 still owe)." {
		t.Fatalf("private reply: %q", got)
	}
	if h.b.nextReminder != scheduled || o.AskedRemindAt.IsZero() {
		t.Fatalf("scheduled reminder moved (%v -> %v) or ask not saved", scheduled, h.b.nextReminder)
	}

	// Again within the hour: nothing posted, told when it can be.
	h.now = h.now.Add(59 * time.Minute)
	h.say(aloush, nil, privately("remind"))
	if rems := h.groupReminders(); len(rems) != 1 {
		t.Fatalf("reminded twice in an hour: %q", rems)
	}
	if got := h.privateTo("dm:" + aloush.ID); len(got) != 2 || got[1] != "The group was reminded at 12:00. You can remind again at 13:00." {
		t.Fatalf("private reply: %q", got)
	}

	// After the hour (and across a restart, which keeps when it was asked).
	h.restart()
	h.now = h.now.Add(time.Minute)
	h.say(aloush, nil, privately("remind"))
	if rems := h.groupReminders(); len(rems) != 2 {
		t.Fatalf("not reminded after an hour: %q", rems)
	}
}

// The reminders are about every order people still owe on in the group, not
// only the asker's, and the hour counts for the whole group.
func TestAskRemindAllOrders(t *testing.T) {
	h := newHarness(t)
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada"}, mention)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}}, Total: 20})
	if lamada := h.b.orders[len(h.b.orders)-1]; !owes(lamada) {
		t.Fatalf("Lamada not split: %s", lamada.Status)
	}

	h.say(aloush, nil, privately("remind"))
	rems := h.groupReminders()
	if len(rems) != 2 || !strings.Contains(rems[0], "Costa") || !strings.Contains(rems[1], "Lamada") {
		t.Fatalf("group reminders: %q", rems)
	}
	if got := h.privateTo("dm:" + aloush.ID); len(got) != 1 || got[0] != "📣 Reminded the group: Costa (1 still owe), Lamada (1 still owe)." {
		t.Fatalf("private reply: %q", got)
	}
	h.now = h.now.Add(10 * time.Minute)
	h.say(islam, nil, privately("remind"))
	if rems := h.groupReminders(); len(rems) != 2 {
		t.Fatalf("group reminded again within the hour: %q", rems)
	}
}

// Any member can ask, even one in no order; someone the bot doesn't know in
// the group gets a private answer and nothing is posted. Other private
// messages still get help.
func TestAskRemindMembersOnly(t *testing.T) {
	h := newHarness(t)
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	h.say(omar, nil, privately("remind")) // omar never wrote in the group
	if rems := h.groupReminders(); len(rems) != 0 {
		t.Fatalf("someone not in the group had it reminded: %q", rems)
	}
	if got := h.privateTo("dm:" + omar.ID); len(got) != 1 || !strings.HasPrefix(got[0], "Nobody owes anything in your groups") {
		t.Fatalf("private reply: %q", got)
	}
	h.say(omar, nil, privately("remind me later"))
	if got := h.privateTo("dm:" + omar.ID); len(got) != 2 || !strings.Contains(got[1], `Send me "remind" here`) {
		t.Fatalf("help: %q", got)
	}

	h.say(ali, nil, text("hi all")) // a member, in no order
	h.say(ali, nil, privately("remind"))
	if rems := h.groupReminders(); len(rems) != 1 {
		t.Fatalf("member's ask not posted: %q", rems)
	}
}

// A private chat may know the initiator by their other account id (WhatsApp:
// phone number in the group, LID in the private chat, or the reverse).
func TestAskRemindByOtherID(t *testing.T) {
	h := newHarness(t)
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	lid := Member{ID: "123456789@lid", Name: aloush.Name}
	h.say(lid, nil, privately("remind"), func(m *Message) { m.FromAlt = aloush.ID })
	if rems := h.groupReminders(); len(rems) != 1 {
		t.Fatalf("not reminded: %q", rems)
	}
}
