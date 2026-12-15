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

// "remind" sent privately by whoever is owed posts the order's payment
// reminder in the group, at most once an hour, and tells them privately.
func TestAskRemindByInitiator(t *testing.T) {
	h := newHarness(t)
	o := h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	scheduled := h.b.nextReminder

	h.say(aloush, nil, privately("Remind!"))
	rems := h.groupReminders()
	if len(rems) != 1 || !strings.Contains(rems[0], "• omar: 100.00") {
		t.Fatalf("group reminders: %q", rems)
	}
	if got := h.privateTo("dm:" + aloush.ID); len(got) != 1 || got[0] != "📣 Reminded the group about the Costa order: 1 still owe." {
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
	if got := h.privateTo("dm:" + aloush.ID); len(got) != 2 || got[1] != "The Costa order was reminded at 12:00. You can remind again at 13:00." {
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

// Only whoever is owed can ask: anyone else, or once everyone has paid, gets a
// private answer and nothing is posted. Other private messages still get help.
func TestAskRemindNothingOwed(t *testing.T) {
	h := newHarness(t)
	h.splitOrder(ItemLine{Item: "latte", Qty: 1, Names: names("omar")})
	h.say(omar, nil, privately("remind"))
	if rems := h.groupReminders(); len(rems) != 0 {
		t.Fatalf("someone not owed had the group reminded: %q", rems)
	}
	if got := h.privateTo("dm:" + omar.ID); len(got) != 1 || !strings.HasPrefix(got[0], "Nobody owes you") {
		t.Fatalf("private reply: %q", got)
	}
	h.say(omar, nil, privately("remind me later"))
	if got := h.privateTo("dm:" + omar.ID); len(got) != 2 || !strings.Contains(got[1], `Send me "remind" here`) {
		t.Fatalf("help: %q", got)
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
