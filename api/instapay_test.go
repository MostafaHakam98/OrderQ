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
	h := newHarness(t) // 12:00 Cairo
	id := h.say(islam, nil, text("Instapay 50 please 🍩"))
	if h.msg.reactions[id] != ReactOK || len(h.llm.calls) != 0 {
		t.Fatalf("not taken as a request: reaction %q, llm calls %d", h.msg.reactions[id], len(h.llm.calls))
	}
	r := h.b.requests[0]
	if r.Amount != 5000 || r.Payee.ID != islam.ID {
		t.Fatalf("request: %+v", r)
	}

	// First reminder 3 hours later, then every 3 hours.
	h.tickUntil(h.now.Add(2*time.Hour + 55*time.Minute))
	if n := len(h.reminders()); n != 0 {
		t.Fatalf("%d reminders before 3 hours", n)
	}
	h.tickUntil(h.now.Add(10 * time.Minute)) // 15:05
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
	h.tickUntil(h.now.Add(6 * time.Hour))
	if n := len(h.reminders()); n != 1 {
		t.Fatalf("%d reminders after closing", n)
	}
}

func TestInstapayMentionClosedByPayee(t *testing.T) {
	h := newHarness(t)
	h.b.remember("g", Member{ID: "7", Name: "Youssef Ouf", Username: "youssef_ouf"})
	id := h.say(ali, nil, text("Instapay @Youssef_Ouf ya shbab"))
	r := h.b.requests[0]
	if r.Amount != 0 || r.Payee.ID != "7" {
		t.Fatalf("request: %+v", r)
	}
	h.tickUntil(h.now.Add(3 * time.Hour))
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

func TestInstapayQuietHoursAndRestart(t *testing.T) {
	h := newHarness(t)
	h.now = h.now.Add(8 * time.Hour) // 20:00 Cairo: 23:00 is too late
	h.say(islam, nil, text("انستا باي ٧٥"))
	r := h.b.requests[0]
	if r.Amount != 7500 {
		t.Fatalf("arabic: %+v", r)
	}
	if got := r.NextAt.In(h.b.loc); got.Day() != 4 || got.Hour() != 10 || got.Minute() != 0 {
		t.Fatalf("next reminder at %v, want 4 Dec 10:00", got)
	}

	// Survives a restart.
	b, err := New(Config{Chat: h.msg, Model: h.llm, Store: h.st, BotUsername: "orderbot", Location: h.b.loc,
		Now: func() time.Time { return h.now }, Rand: h.b.rnd})
	if err != nil {
		t.Fatal(err)
	}
	h.b = b
	if len(h.b.requests) != 1 || h.b.requests[0].Amount != 7500 {
		t.Fatalf("after restart: %+v", h.b.requests)
	}

	// 10:00, 13:00, 16:00, 19:00, then 10:00 the next day: never at night.
	h.tickUntil(time.Date(2026, 12, 5, 10, 30, 0, 0, h.b.loc))
	if n := len(h.reminders()); n != 5 {
		t.Fatalf("%d reminders, want 5", n)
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

// mentioner is a chat that can mention people (like WhatsApp).
type mentioner struct {
	*fakeMessenger
	ids []string
	all bool
}

func (m *mentioner) MentionText(p Member) string { return "@" + strings.Split(p.ID, "@")[0] }

func (m *mentioner) SendMentions(ctx context.Context, chat, text string, ids []string, all bool) (string, error) {
	m.ids, m.all = ids, all
	return m.SendText(ctx, chat, text)
}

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
