package api

import (
	"context"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"orderbot/store"
)

// --- fakes ---

type sent struct {
	chat, id, text string
	at             time.Time
}

// fakeMessenger is a chat that mentions people like Telegram does.
type fakeMessenger struct {
	now       func() time.Time
	n         int
	sent      []sent
	edits     map[string]string // msg id -> latest text
	reactions map[string]string // msg id -> emoji
	ids       []string          // who the last SendMentions mentioned
	all       bool              // and whether it mentioned everyone
	typing    atomic.Int32      // "typing…" shown (from the bot's goroutine)
}

func newFakeMessenger() *fakeMessenger {
	return &fakeMessenger{edits: map[string]string{}, reactions: map[string]string{}}
}

func (f *fakeMessenger) SendText(_ context.Context, chat, text string) (string, error) {
	f.n++
	id := fmt.Sprintf("bot%d", f.n)
	f.sent = append(f.sent, sent{chat, id, text, f.now()})
	return id, nil
}

func (f *fakeMessenger) EditText(_ context.Context, _, id, text string) error {
	f.edits[id] = text
	return nil
}

func (f *fakeMessenger) FetchImage(_ context.Context, id string) ([]byte, string, error) {
	return []byte(id), "image/jpeg", nil
}

func (f *fakeMessenger) React(_ context.Context, _, id, emoji string) error {
	f.reactions[id] = emoji
	return nil
}

func (f *fakeMessenger) Typing(context.Context, string) error {
	f.typing.Add(1)
	return nil
}

func (f *fakeMessenger) MentionText(m Member) string { return atName(m) }

func (f *fakeMessenger) SendMentions(ctx context.Context, chat, text string, ids []string, all bool) (string, error) {
	f.ids, f.all = ids, all
	return f.SendText(ctx, chat, text)
}

func (f *fakeMessenger) EditMentions(ctx context.Context, chat, id, text string, ids []string) error {
	f.ids = ids
	return f.EditText(ctx, chat, id, text)
}

type fakeLLM struct {
	next     []Interpretation
	calls    []Context
	fn       func(Context) Interpretation // used when next is empty
	receipt  Receipt
	receipts int
}

func (f *fakeLLM) ReadReceipt(_ context.Context, _ ReceiptContext, img []byte, _ string) (Receipt, error) {
	f.receipts++
	if string(img) != "jpeg" {
		return Receipt{}, nil
	}
	return f.receipt, nil
}

func (f *fakeLLM) Interpret(_ context.Context, c Context) (Interpretation, error) {
	f.calls = append(f.calls, c)
	if len(f.next) == 0 && f.fn != nil {
		return f.fn(c), nil
	}
	if len(f.next) == 0 {
		return Interpretation{Intent: IntentNone, Confident: true}, nil
	}
	in := f.next[0]
	f.next = f.next[1:]
	return in, nil
}

type harness struct {
	t      *testing.T
	config Config
	b      *Service
	msg    *fakeMessenger
	llm    *fakeLLM
	st     *store.Store
	now    time.Time
	n      int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	loc, _ := time.LoadLocation("Africa/Cairo")
	h := &harness{t: t, msg: newFakeMessenger(), llm: &fakeLLM{}, st: st,
		now: time.Date(2026, 12, 3, 12, 0, 0, 0, loc)}
	h.msg.now = func() time.Time { return h.now }
	h.config = Config{Chat: h.msg, Model: h.llm, Store: st, BotUsername: "orderbot", Location: loc,
		Now: func() time.Time { return h.now }, Rand: rand.New(rand.NewPCG(1, 2)), DefaultCutoff: 30 * time.Minute}
	h.restart()
	return h
}

// restart replaces the bot with a new one on the same store and chat.
func (h *harness) restart() {
	h.t.Helper()
	b, err := New(h.config)
	if err != nil {
		h.t.Fatal(err)
	}
	h.b = b
}

var (
	islam = Member{ID: "1", Name: "Islam Ahmed", Username: "islam_a"}
	ali   = Member{ID: "3", Name: "Ali"}
	omar  = Member{ID: "4", Name: "Omar"}
	marv  = Member{ID: "5", Name: "Marven Fawzy"}
)

// say sends a message whose interpretation is in; it returns the message id.
func (h *harness) say(from Member, in *Interpretation, opts ...func(*Message)) string {
	h.n++
	m := Message{ChatID: "g", MsgID: fmt.Sprintf("u%d", h.n), From: from, Text: "add 1 item"}
	for _, o := range opts {
		o(&m)
	}
	if in != nil {
		h.llm.next = append(h.llm.next, *in)
	}
	h.b.HandleMessage(context.Background(), m)
	return m.MsgID
}

var asRe = regexp.MustCompile(`(?s)^as ([^:]+): (.*)$`)

// sayAs sends "as <name>: <text>" as that person sent <text>, so one test can
// play several people without the dev commands.
func (h *harness) sayAs(text string, in *Interpretation, opts ...func(*Message)) string {
	p := asRe.FindStringSubmatch(text)
	if p == nil {
		h.t.Fatalf("sayAs: %q has no \"as <name>:\"", text)
	}
	from := Member{ID: "p:" + p[1], Name: p[1]}
	return h.say(from, in, append([]func(*Message){func(m *Message) { m.Text = p[2] }}, opts...)...)
}

func (h *harness) lastSent() sent { return h.msg.sent[len(h.msg.sent)-1] }

func mention(m *Message) { m.MentionsBot = true }

func replyTo(id string) func(*Message) { return func(m *Message) { m.ReplyToMsgID = id } }

func names(ns ...string) []NameQty {
	out := make([]NameQty, len(ns))
	for i, n := range ns {
		out[i] = NameQty{Name: n}
	}
	return out
}

// The three lists from the real group chat, as the LLM returns them.
func lamada1() []ItemLine {
	return []ItemLine{
		{Item: "crispy zinger tortella", Qty: 4, Names: names("amged", "islam")},
		{Item: "\u2060sauce gebna", Qty: 2},
		{Item: "crispy tortella not spicy", Qty: 1, Names: names("yasmina")},
		{Item: "crispy zinger fino xl", Qty: 1, Names: names("marven")},
		{Item: "paneh xl fini", Qty: 1, Names: names("marven")},
		{Item: "double lambirger", Qty: 1, Names: names("david")},
	}
}

func lamada2() []ItemLine {
	l := lamada1()
	l[1].Qty = 1
	return append(l,
		ItemLine{Item: "shish tawook tortella", Qty: 1},
		ItemLine{Item: "sweet chilli sauce", Qty: 2})
}

func lamada3() []ItemLine {
	return append(lamada2(), ItemLine{Item: "el akil pane", Qty: 1, Names: names("Omar")})
}

func list(lines []ItemLine) *Interpretation {
	return &Interpretation{Intent: IntentOrderList, Confident: true, OrderRef: "Lamada", Lines: lines}
}

func (h *harness) open(from Member) string {
	return h.say(from, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada"}, mention)
}

// --- tests ---

func TestIgnoresMessagesWithoutOrderOrMention(t *testing.T) {
	h := newHarness(t)
	h.say(ali, nil)
	if len(h.llm.calls) != 0 {
		t.Fatal("LLM called without an order or a mention")
	}
}

func TestFullLamadaFlow(t *testing.T) {
	h := newHarness(t)
	start := h.open(islam)
	if h.msg.reactions[start] != ReactOK {
		t.Fatalf("open: reaction %q", h.msg.reactions[start])
	}

	for _, step := range []struct {
		from  Member
		lines []ItemLine
	}{{islam, lamada1()}, {ali, lamada2()}, {omar, lamada3()}} {
		id := h.say(step.from, list(step.lines))
		if h.msg.reactions[id] != ReactOK {
			t.Fatalf("list by %s: reaction %q", step.from.Name, h.msg.reactions[id])
		}
	}
	// Sender account names must never reach the LLM.
	for _, c := range h.llm.calls {
		for _, o := range c.Orders {
			for _, l := range o.Lines {
				for _, n := range l.Names {
					if n == "Islam Ahmed" || n == "Ali" {
						t.Fatalf("account name sent to the LLM: %v", l)
					}
				}
			}
		}
	}

	// Only the initiator can close.
	id := h.say(ali, &Interpretation{Intent: IntentClose, Confident: true})
	if h.msg.reactions[id] != ReactHuh {
		t.Fatal("non-initiator closed the order")
	}
	h.say(ali, nil, replyTo(id), func(m *Message) { m.Text = "?" })
	if last := h.msg.sent[len(h.msg.sent)-1].text; !strings.Contains(last, "Only Islam Ahmed") {
		t.Fatalf("? reply: %q", last)
	}

	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	summary := h.msg.sent[len(h.msg.sent)-1].text
	for _, want := range []string{"Lamada order closed", "1. 4x crispy zinger tortella (amged, islam)",
		"2. 1x sauce gebna (Islam Ahmed)", "9. 1x el akil pane (Omar)", "sauce gebna 2→1 (by Ali)"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q:\n%s", want, summary)
		}
	}

	// Prices in two messages, then the total.
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Prices: []Price{
		{1, 85}, {2, 15}, {3, 80}, {4, 120}, {5, 110}}})
	id = h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Total: 1100, Delivery: 25})
	if h.msg.reactions[id] != ReactHuh {
		t.Fatal("split posted with missing prices")
	}
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Total: 1100, Delivery: 25, Prices: []Price{
		{6, 150}, {7, 90}, {8, 10}, {9, 100}}})

	var o *Order
	for _, x := range h.b.orders {
		o = x
	}
	if o.Status != StatusSplit || len(o.Shares) != 7 {
		t.Fatalf("status %s, shares %d", o.Status, len(o.Shares))
	}
	var total int64
	byName := map[string]*Share{}
	for _, s := range o.Shares {
		total += s.Amount
		byName[s.Name] = s
	}
	if total != 110000 {
		t.Fatalf("shares add up to %d", total)
	}
	// "islam" (written) matched Islam Ahmed's account, so their sauce gebna joins the same share.
	if s := byName["islam"]; s == nil || s.AccountID != "1" {
		t.Fatalf("islam share: %+v", s)
	}
	if byName["Islam Ahmed"] != nil {
		t.Fatal("Islam Ahmed got a separate share")
	}

	// Marven was never seen before; reacting 👍 matches "marven" by first name.
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: ReactOK, Added: true})
	if !byName["marven"].Paid {
		t.Fatal("marven not marked paid")
	}
	// Removing the reaction marks unpaid again; other emojis are ignored.
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: "🔥", Added: false})
	if !byName["marven"].Paid {
		t.Fatal("other emoji changed payment")
	}
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: ReactOK, Added: false})
	if byName["marven"].Paid {
		t.Fatal("removing 👍 didn't mark unpaid")
	}
	// Any skin tone pays, and switching 👍 to another tone (WhatsApp sends the
	// old one removed, then the new one) leaves it paid.
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: "👍🏽", Added: true})
	if !byName["marven"].Paid {
		t.Fatal("👍🏽 didn't mark paid")
	}
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: "👍🏽", Added: false})
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: marv, Emoji: "👍🏿", Added: true})
	if !byName["marven"].Paid {
		t.Fatal("switching tones left it unpaid")
	}

	// Items were learned, under a key that case and invisible characters
	// from copy-pastes don't change.
	items := h.b.menu("LA\u2060MADA ").items
	if len(items) != 9 {
		t.Fatalf("learned items: %v", items)
	}

	// After the split, chatter no longer goes to the LLM.
	calls := len(h.llm.calls)
	h.say(ali, nil)
	if len(h.llm.calls) != calls {
		t.Fatal("LLM called after the split")
	}
}

func TestRepostDroppingLines(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, list(lamada1()))
	h.say(ali, list(lamada2()))

	// Ali reposts without Islam's sauce gebna and without his own sweet chilli sauce.
	l := lamada2()
	l = append(l[:1], l[2:]...) // drop sauce gebna (Islam's)
	l = l[:len(l)-1]            // drop sweet chilli sauce (Ali's)
	id := h.say(ali, list(l))
	if h.msg.reactions[id] != ReactLook {
		t.Fatalf("reaction %q, want 👀", h.msg.reactions[id])
	}
	o := h.b.orders[0]
	has := func(item string) bool {
		for _, x := range o.Lines {
			if x.Item == item {
				return true
			}
		}
		return false
	}
	if !has("sauce gebna") {
		t.Fatal("someone else's line was dropped")
	}
	if has("sweet chilli sauce") {
		t.Fatal("poster's own dropped line was kept")
	}
}

func TestFreeTextChanges(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "Pepsi", Qty: 1}}})
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi", Qty: 2}}})
	o := h.b.orders[0]
	if len(o.Lines) != 2 || o.Lines[0].OwnerID != "3" || o.Lines[1].OwnerID != "4" {
		t.Fatalf("lines: %+v %+v", o.Lines[0], o.Lines[1])
	}
	// "remove my pepsi" from Omar removes only his.
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "remove", Item: "pepsi"}}})
	if len(o.Lines) != 1 || o.Lines[0].OwnerID != "3" {
		t.Fatalf("after remove: %+v", o.Lines)
	}
	// Removing something that isn't there changes nothing and reacts 🤔.
	id := h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{
		{Op: "add", Item: "fries", Qty: 1}, {Op: "remove", Item: "burger"}}})
	if h.msg.reactions[id] != ReactHuh || len(o.Lines) != 1 {
		t.Fatalf("partial change applied: %+v", o.Lines)
	}
}

func TestRoutingWithTwoOrders(t *testing.T) {
	h := newHarness(t)
	a := h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Koshary"}, mention)

	add := &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}}
	h.say(omar, add, replyTo(a))
	if len(h.b.orders[0].Lines) != 1 || len(h.b.orders[1].Lines) != 0 {
		t.Fatal("reply didn't route to the Lamada order")
	}
	ref := *add
	ref.OrderRef = "koshary"
	h.say(omar, &ref)
	if len(h.b.orders[1].Lines) != 1 {
		t.Fatal("order_ref didn't route to the Koshary order")
	}
}

func TestRoutingByStatus(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi", Names: names("omar")}}})
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.open(ali) // a second order, still open

	// Items go to the only open order, the total to the only closed one, no reply needed.
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "fries"}}})
	if len(h.b.orders[1].Lines) != 1 {
		t.Fatal("items didn't go to the open order")
	}
	id := h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}}, Total: 20})
	if h.msg.reactions[id] != ReactOK || h.b.orders[0].Status != StatusSplit {
		t.Fatal("total didn't go to the closed order")
	}
}

func TestUnsureDoesNothing(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	id := h.say(islam, &Interpretation{Intent: IntentClose, Confident: false})
	if h.msg.reactions[id] != ReactHuh || h.b.orders[0].Status != StatusOpen {
		t.Fatal("unsure close was applied")
	}
}

func TestTickAutoCloseReminderRetention(t *testing.T) {
	h := newHarness(t)
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada", CloseInMinutes: 30}, mention)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	o := h.b.orders[0]

	h.now = h.now.Add(29*time.Minute + closeGrace)
	h.b.Tick(context.Background())
	if o.Status != StatusOpen {
		t.Fatal("closed too early")
	}
	h.now = h.now.Add(time.Minute)
	h.b.Tick(context.Background())
	if o.Status != StatusClosed {
		t.Fatal("timer didn't close the order")
	}

	h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}}, Total: 30, Delivery: 10})
	if o.Status != StatusSplit {
		t.Fatal("not split")
	}

	// Reminders: none the day the order (and request) are made, then once a
	// day, between 10:00 and 22:00 Cairo time, each followed right away by
	// the chat's Instapay reminders.
	h.say(ali, nil, func(m *Message) { m.Text = "Instapay 20 please" })
	l := h.now.In(h.b.loc)
	start := time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, h.b.loc)
	splitAt := len(h.msg.sent)
	h.tickUntil(start)
	for _, s := range h.msg.sent[splitAt:] {
		if strings.HasPrefix(s.text, "Payment reminder") || strings.Contains(s.text, "Instapay reminder") {
			t.Fatalf("reminded the day the order was made: %q", s.text)
		}
	}
	sentBefore := len(h.msg.sent)
	h.tickUntil(start.Add(72 * time.Hour))
	var at []time.Time
	sent := h.msg.sent[sentBefore:]
	for i, s := range sent {
		if !strings.HasPrefix(s.text, "Payment reminder") {
			continue
		}
		if i+1 == len(sent) || !strings.HasPrefix(sent[i+1].text, "@all Instapay reminder: 20.00 EGP") || !sent[i+1].at.Equal(s.at) {
			t.Fatalf("payment reminder at %v not followed by the Instapay one", s.at)
		}
		at = append(at, s.at.In(h.b.loc))
		if !strings.Contains(s.text, "• Ali: 30.00\n\nTransfer to @islam_a\n") {
			t.Fatalf("reminder doesn't say who to pay:\n%s", s.text)
		}
	}
	if len(at) != 3 {
		t.Fatalf("%d reminders in 3 days, want 3: %v", len(at), at)
	}
	for i, r := range at {
		w := reminderWindows[0]
		from := time.Date(r.Year(), r.Month(), r.Day(), w[0], 0, 0, 0, h.b.loc)
		to := from.Add(time.Duration(w[1]-w[0])*time.Hour + 5*time.Minute) // sent at the next 5-minute tick
		if r.Before(from) || r.After(to) || r.YearDay() != start.YearDay()+i {
			t.Errorf("reminder %d at %v, want day %d in %d:00-%d:00", i, r, i+1, w[0], w[1])
		}
	}

	// Unpaid orders are kept past a week.
	h.now = o.CreatedAt.Add(8 * 24 * time.Hour)
	h.b.Tick(context.Background())
	if len(h.b.orders) != 1 {
		t.Fatal("unpaid order deleted")
	}
}

// A reminder is picked in what is left of the window the bot is in (it may
// have restarted there), else in the next day's, never twice in one window.
func TestPickReminder(t *testing.T) {
	h := newHarness(t)
	at := func(day, hour, min int) time.Time { return time.Date(2026, 12, day, hour, min, 0, 0, h.b.loc) }
	for _, c := range []struct {
		after    time.Time
		from, to time.Time
	}{
		{at(3, 8, 0), at(3, 10, 0), at(3, 22, 0)},
		{at(3, 16, 21), at(3, 16, 21), at(3, 22, 0)},
		{h.b.reminderWindowEnd(at(3, 16, 30)), at(4, 10, 0), at(4, 22, 0)},
		{at(3, 22, 30), at(4, 10, 0), at(4, 22, 0)},
	} {
		for range 50 {
			if got := h.b.pickReminder(c.after); !got.After(c.after) || got.Before(c.from) || !got.Before(c.to) {
				t.Fatalf("after %v: %v, want in [%v, %v)", c.after, got, c.from, c.to)
			}
		}
	}
}

// A restart after the day's reminder doesn't remind again that day.
func TestReminderNotRepeatedAfterRestart(t *testing.T) {
	h := newHarness(t) // 12:00 Cairo
	h.b.Tick(context.Background())
	sent := h.b.nextReminder
	h.tickUntil(sent.Add(5 * time.Minute))
	h.restart()
	h.b.Tick(context.Background())
	day := func(t time.Time) int { return t.In(h.b.loc).YearDay() }
	if day(h.b.nextReminder) != day(sent)+1 {
		t.Fatalf("reminded at %v, next after restart %v, want the next day", sent, h.b.nextReminder)
	}
}

func TestOrdersSurviveRestart(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, list(lamada1()))
	h.restart()
	if len(h.b.orders) != 1 || len(h.b.orders[0].Lines) != 6 || h.b.orders[0].ID == 0 {
		t.Fatalf("reloaded: %+v", h.b.orders)
	}
}

func TestSettledOrdersKeptTwoDays(t *testing.T) {
	h := newHarness(t)
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada", CloseInMinutes: 30}, mention)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	o := h.b.orders[0]
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, 20}}, Total: 30, Delivery: 10})
	if o.Status != StatusSplit {
		t.Fatal("not split")
	}
	pay := func(added bool) {
		h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: o.SplitMsgID, From: ali, Emoji: ReactOK, Added: added})
	}
	tickAt := func(d time.Duration) {
		h.now = h.now.Add(d)
		h.b.Tick(context.Background())
	}

	// Paid, then the payment undone within the 2 days: the clock stops.
	pay(true)
	tickAt(0)
	tickAt(47 * time.Hour)
	if len(h.b.orders) != 1 {
		t.Fatal("settled order deleted before 2 days")
	}
	pay(false)
	tickAt(2 * time.Hour)
	if len(h.b.orders) != 1 || !o.SettledAt.IsZero() {
		t.Fatal("unpaid again but still counted as settled")
	}

	// Paid again: kept 2 days from now, then gone from memory and the database.
	pay(true)
	tickAt(0)
	tickAt(47 * time.Hour)
	if len(h.b.orders) != 1 {
		t.Fatal("deleted before 2 days")
	}
	tickAt(time.Hour)
	if len(h.b.orders) != 0 {
		t.Fatal("settled order kept past 2 days")
	}
	if stored, _ := h.st.LoadOrders(); len(stored) != 0 {
		t.Fatal("settled order still in the database")
	}

	// Cancelled orders: the same 2 days.
	h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	h.say(islam, &Interpretation{Intent: IntentCancel, Confident: true})
	tickAt(0)
	tickAt(47 * time.Hour)
	if len(h.b.orders) != 1 {
		t.Fatal("cancelled order deleted before 2 days")
	}
	tickAt(time.Hour)
	if stored, _ := h.st.LoadOrders(); len(h.b.orders) != 0 || len(stored) != 0 {
		t.Fatal("cancelled order kept past 2 days")
	}
}
