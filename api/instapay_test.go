package api

import (
	"context"
	"strings"
	"testing"
	"time"
)

func text(s string) func(*Message) { return func(m *Message) { m.Text = s } }

func (h *harness) react(from Member, msgID string, emoji string) {
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: msgID, From: from, Emoji: emoji, Added: true})
}

// reminders returns the Instapay reminders sent so far.
func (h *harness) reminders() []sent {
	var out []sent
	for _, s := range h.msg.sent {
		if strings.HasPrefix(s.text, "@all Instapay reminder") {
			out = append(out, s)
		}
	}
	return out
}

// tickUntil runs the clock forward in 5-minute steps, ticking like main does.
func (h *harness) tickUntil(t time.Time) {
	for h.now.Before(t) {
		h.now = h.now.Add(5 * time.Minute)
		h.b.Tick(context.Background())
	}
}

func TestInstapayAmountClosedBySender(t *testing.T) {
	h := newHarness(t)
	h.now = h.now.Add(-5 * time.Hour) // 07:00 Cairo
	id := h.say(islam, nil, text("Instapay 50 please 🍩"))
	if h.msg.reactions[id] != ReactOK || len(h.llm.calls) != 0 {
		t.Fatalf("not taken as a request: reaction %q, llm calls %d", h.msg.reactions[id], len(h.llm.calls))
	}
	r := h.b.requests[0]
	if r.Amount != 5000 || r.Payee.ID != islam.ID {
		t.Fatalf("request: %+v", r)
	}

	// Not reminded the day it was made; the first reminder goes out with the
	// next day's payment reminder, and not before.
	h.b.Tick(context.Background())
	h.tickUntil(h.b.nextReminder.Add(5 * time.Minute))
	if n := len(h.reminders()); n != 0 {
		t.Fatalf("%d reminders the day the request was made", n)
	}
	next := h.b.nextReminder
	h.tickUntil(next.Add(-5 * time.Minute))
	if n := len(h.reminders()); n != 0 {
		t.Fatalf("%d reminders before the payment reminder", n)
	}
	h.tickUntil(next.Add(5 * time.Minute))
	rems := h.reminders()
	if len(rems) != 1 || !strings.Contains(rems[0].text, "50.00 EGP to @islam_a") {
		t.Fatalf("reminders: %+v", rems)
	}

	// Someone else's 👍 doesn't close it; islam's 👍 on a reminder does.
	h.react(ali, rems[0].id, ReactOK)
	h.react(islam, rems[0].id, "🔥")
	if len(h.b.requests) != 1 {
		t.Fatal("closed by the wrong reaction")
	}
	h.react(islam, rems[0].id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("not closed by islam's 👍")
	}
	if stored, _ := h.st.LoadRequests(); len(stored) != 0 {
		t.Fatal("closed request still in the database")
	}
	h.tickUntil(h.now.Add(24 * time.Hour))
	if n := len(h.reminders()); n != 1 {
		t.Fatalf("%d reminders after closing", n)
	}
}

func TestInstapayMentionClosedByPayee(t *testing.T) {
	h := newHarness(t)
	h.b.remember("g", Member{ID: "7", Name: "Youssef Ouf", Username: "youssef_ouf"})
	h.now = h.now.Add(-5 * time.Hour) // 07:00 Cairo
	id := h.say(ali, nil, text("Instapay @Youssef_Ouf ya shbab"))
	r := h.b.requests[0]
	if r.Amount != 0 || r.Payee.ID != "7" {
		t.Fatalf("request: %+v", r)
	}
	h.tickUntil(h.now.Add(39 * time.Hour)) // 22:00 the next day: its first reminder
	if rems := h.reminders(); len(rems) != 1 || !strings.HasPrefix(rems[0].text, "@all Instapay reminder: to @youssef_ouf") {
		t.Fatalf("reminders: %+v", rems)
	}
	// 👍 from youssef on the original message closes it.
	h.react(Member{ID: "7", Name: "Youssef Ouf", Username: "youssef_ouf"}, id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("not closed by the payee")
	}

	// The sender can close a mention request too.
	id = h.say(ali, nil, text("instapay @youssef_ouf"))
	h.react(ali, id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("not closed by the sender")
	}

	// A payee the bot hasn't seen is matched by username when they react.
	id = h.say(ali, nil, text("Instapay @new_person 120"))
	if r := h.b.requests[0]; r.Payee.Username != "new_person" || r.Amount != 12000 {
		t.Fatalf("unseen payee: %+v", r)
	}
	h.react(Member{ID: "8", Name: "New", Username: "New_Person"}, id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("unseen payee couldn't close it")
	}

	// Platform-reported mentions (WhatsApp, Telegram users without a username) win.
	id = h.say(ali, nil, text("Instapay @201222222222 100"), func(m *Message) {
		m.Mentions = []Member{{ID: "201222222222@s.whatsapp.net"}}
	})
	if r := h.b.requests[0]; r.Payee.ID != "201222222222@s.whatsapp.net" || r.Amount != 10000 {
		t.Fatalf("whatsapp mention: %+v", r)
	}
	h.react(Member{ID: "201222222222@s.whatsapp.net"}, id, ReactOK)
	if len(h.b.requests) != 0 {
		t.Fatal("whatsapp payee couldn't close it")
	}
}

func TestInstapayWaitAndRestart(t *testing.T) {
	h := newHarness(t)
	h.now = h.now.Add(9*time.Hour + 30*time.Minute) // 21:30 Cairo, inside the 10:00-22:00 window
	h.say(islam, nil, text("انستا باي ٧٥"))
	r := h.b.requests[0]
	if r.Amount != 7500 {
		t.Fatalf("arabic: %+v", r)
	}
	// Survives a restart.
	h.restart()
	if len(h.b.requests) != 1 || h.b.requests[0].Amount != 7500 {
		t.Fatalf("after restart: %+v", h.b.requests)
	}

	// Not on the day it was made; then once a day with the payment
	// reminders: 4 and 5 Dec, 10:00-22:00.
	h.tickUntil(time.Date(2026, 12, 4, 0, 0, 0, 0, h.b.loc))
	if n := len(h.reminders()); n != 0 {
		t.Fatalf("%d reminders within 2 hours", n)
	}
	h.tickUntil(time.Date(2026, 12, 5, 23, 30, 0, 0, h.b.loc))
	if n := len(h.reminders()); n != 2 {
		t.Fatalf("%d reminders, want 2", n)
	}
}

func TestInstapayNotARequest(t *testing.T) {
	h := newHarness(t)
	for _, s := range []string{"do you have instapay?", "instapayment failed", "pay me on Instapay later"} {
		h.say(islam, nil, text(s))
	}
	if len(h.b.requests) != 0 {
		t.Fatalf("requests: %+v", h.b.requests)
	}
}

// mentioner is a chat that mentions people like WhatsApp does: by number.
type mentioner struct{ *fakeMessenger }

func (m *mentioner) MentionText(p Member) string { return "@" + strings.Split(p.ID, "@")[0] }

// With a chat that can mention, the reminder mentions the payee directly, even
// one the bot has never seen, and everyone in the chat.
func TestInstapayRemindersMention(t *testing.T) {
	h := newHarness(t)
	mn := &mentioner{fakeMessenger: h.msg}
	h.b.msg = mn
	h.say(ali, nil, text("Instapay @201222222222 ya shbab"), func(m *Message) {
		m.Mentions = []Member{{ID: "201222222222@s.whatsapp.net"}}
	})
	h.b.remindRequestsNow(context.Background(), "g")
	rems := h.reminders()
	want := "@all Instapay reminder: to @201222222222.\n@201222222222, react 👍 here once everyone has paid."
	if len(rems) != 1 || rems[0].text != want || !mn.all || len(mn.ids) != 1 || mn.ids[0] != "201222222222@s.whatsapp.net" {
		t.Fatalf("reminder %+v, ids %v, all %v", rems, mn.ids, mn.all)
	}
}
