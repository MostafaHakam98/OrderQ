// Package api is the platform-independent core: orders, merging, the split,
// payments and the daily jobs. Chat platforms talk to it through Chat and
// by calling HandleMessage / HandleReaction / Tick.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reactions the bot uses. All exist in Telegram's reaction set.
const (
	ReactOK    = "👍" // understood and applied; also the "I paid" reaction on the split
	ReactHuh   = "🤔" // not understood / not allowed / LLM unavailable: nothing changed
	ReactLook  = "👀" // applied, but something needs attention
	ReactSaved = "💳" // a payment link was saved
)

const maxReasons = 500

// Config wires the service.
type Config struct {
	Chat        Chat
	Model       Model
	Store       Store
	BotUsername string
	Location    *time.Location // where reminder hours and cutoff times are (required)
	Now         func() time.Time
	Rand        *rand.Rand
	Log         *slog.Logger
	// DevImpersonate lets one account play several people for testing:
	// "as ali: add 1 pepsi" is handled as if Ali sent "add 1 pepsi", and
	// "as ali: paid" / "as ali: unpaid" act like Ali's 👍 on the latest split.
	DevImpersonate bool
	// ReadAll sends every group message to the model, with the messages
	// before it, instead of only those that look like orders. Only for a
	// model that runs locally (main checks), since it sees all chatter.
	// The bot stays silent about messages it wasn't sure of.
	ReadAll bool
	// DefaultCutoff closes orders that were opened without a cutoff time
	// this long after opening (required).
	DefaultCutoff time.Duration
}

// Service is the order logic. It is safe for concurrent use.
type Service struct {
	mu       sync.Mutex
	msg      Chat
	llm      Model
	st       Store
	username string
	loc      *time.Location
	now      func() time.Time
	rnd      *rand.Rand
	base     *slog.Logger // the configured logger
	log      *slog.Logger // base, scoped to the event being handled (see scope)

	dev           bool
	defaultCutoff time.Duration
	orders        []*Order
	requests      []*Request                   // Instapay requests still reminding
	members       map[string]map[string]Member // chat -> account id -> member (memory only)
	oriented      map[string]time.Time         // chat -> when its member list was last loaded
	reasons       map[string]string            // chat/msg -> why the bot reacted 🤔
	pending       map[string]*pendingChoice    // chat/question msg -> message waiting for "which order?"
	readAll       bool
	recent        map[string][]recentLine // chat -> latest messages, for ReadAll (memory only)
	nextReminder  time.Time
	lastReminder  time.Time // when the scheduled payment reminders were last sent (stored)
}

// New creates a bot and loads stored orders.
func New(c Config) (*Service, error) {
	svc := &Service{msg: c.Chat, llm: c.Model, st: c.Store, username: c.BotUsername, loc: c.Location,
		now: c.Now, rnd: c.Rand, log: c.Log, dev: c.DevImpersonate, defaultCutoff: c.DefaultCutoff,
		members: map[string]map[string]Member{}, oriented: map[string]time.Time{}, reasons: map[string]string{}, pending: map[string]*pendingChoice{},
		readAll: c.ReadAll, recent: map[string][]recentLine{}}
	if svc.loc == nil || svc.defaultCutoff <= 0 {
		return nil, fmt.Errorf("api: Config needs a Location and a DefaultCutoff")
	}
	if svc.now == nil {
		svc.now = time.Now
	}
	if svc.rnd == nil {
		svc.rnd = rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))
	}
	if svc.log == nil {
		svc.log = slog.Default()
	}
	svc.base = svc.log
	stored, err := svc.st.LoadOrders()
	if err != nil {
		return nil, err
	}
	for id, data := range stored {
		o := &Order{}
		if err := json.Unmarshal(data, o); err != nil {
			svc.log.Error("stored order unreadable, skipped", "order_id", id, "err", err)
			continue
		}
		o.ID = id
		// Orders from before 2026-12-07 may have no close time (it was
		// worked out at each tick), and initiators' shares that aren't marked
		// paid (split before that was done).
		if o.Status == StatusOpen && o.ClosesAt.IsZero() {
			o.ClosesAt = o.CreatedAt.Add(svc.defaultCutoff)
		}
		for _, s := range o.Shares {
			if s.AccountID != "" {
				o.claim(s, Member{ID: s.AccountID, Username: s.Username})
			}
		}
		svc.orders = append(svc.orders, o)
	}
	sort.Slice(svc.orders, func(i, j int) bool { return svc.orders[i].ID < svc.orders[j].ID })
	if err := svc.loadRequests(); err != nil {
		return nil, err
	}
	sort.Slice(svc.requests, func(i, j int) bool { return svc.requests[i].ID < svc.requests[j].ID })
	if svc.lastReminder, err = svc.st.LastReminder(); err != nil {
		return nil, err
	}
	svc.log.Info("state loaded", "orders", len(svc.orders), "requests", len(svc.requests), "last_reminder", svc.lastReminder)
	return svc, nil
}

// HandleMessage handles one incoming message.
func (svc *Service) HandleMessage(ctx context.Context, m Message) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("message", "chat", m.ChatID, "msg", m.MsgID)()
	if m.From.ID == "" {
		return
	}
	if m.Private {
		if !svc.handleAskRemind(ctx, m) {
			svc.help(ctx, m)
		}
		return
	}
	svc.orient(ctx, m.ChatID)
	svc.log.Debug("message in", "photo", m.ImageID != "", "to_bot", m.MentionsBot || m.ReplyToBot,
		"reply_to", m.ReplyToMsgID, "chars", len([]rune(m.Text)))
	if svc.dev && svc.devCommand(ctx, &m) {
		return
	}
	svc.remember(m.ChatID, m.From)
	recent := svc.addRecent(m)

	text := strings.TrimSpace(m.Text)
	if text == "?" && m.ReplyToMsgID != "" {
		if r, ok := svc.reasons[msgKey(m.ChatID, m.ReplyToMsgID)]; ok {
			svc.log.Info("explained a failure", "about_msg", m.ReplyToMsgID)
			svc.send(ctx, m.ChatID, r)
		}
		return
	}
	if svc.handleIntroRequest(ctx, m) || svc.answerChoice(ctx, m) {
		return
	}
	if svc.handlePayLink(ctx, m) {
		return
	}
	if svc.handleInstapay(ctx, m) {
		return
	}
	if svc.handleCutoff(ctx, m) || svc.handleCloseWords(ctx, m) || svc.handleListRequest(ctx, m) {
		return
	}
	if m.ImageID != "" {
		svc.handleImage(ctx, m, nil)
		return
	}
	if rl, ok := parseList(m.Text); ok {
		svc.handleList(ctx, m, rl, nil)
		return
	}
	active := svc.active(m.ChatID)
	if text == "" {
		return
	}
	c := svc.context(m, active)
	switch {
	case m.MentionsBot || m.ReplyToBot:
	case svc.readAll:
		m.quiet = true
		c.Recent = recent
	case len(active) == 0 || !looksLikeOrder(text, svc.activeItems(active)):
		svc.log.Debug("ignored: chatter", "active_orders", len(active))
		return // chatter: not worth an LLM call
	}

	if in, ok := svc.interpret(ctx, m, c); ok {
		svc.apply(ctx, m, in, active, nil)
	}
}

// interpret asks the model what m means, given c. If the model can't answer,
// it tells the sender and returns false.
func (svc *Service) interpret(ctx context.Context, m Message, c Context) (in Interpretation, ok bool) {
	call := func() (err error) {
		in, err = svc.llm.Interpret(ctx, c)
		return err
	}
	var took time.Duration
	var err error
	if m.quiet { // no "typing…" for every message
		started := time.Now()
		err = call()
		took = time.Since(started).Round(100 * time.Millisecond)
	} else {
		took, err = svc.think(ctx, m.ChatID, call)
	}
	if err != nil {
		svc.log.Error("llm failed", "took", took, "impact", "message not handled, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't reach the language model. Please send it again in a bit.")
		return in, false
	}
	svc.log.Info("interpreted", "intent", in.Intent, "confident", in.Confident, "order_ref", in.OrderRef,
		"lines", len(in.Lines), "ops", len(in.Ops), "prices", len(in.Prices), "took", took)
	return in, true
}

// think runs a model call, showing "typing…" meanwhile, and says how long it took.
func (svc *Service) think(ctx context.Context, chatID string, call func() error) (time.Duration, error) {
	stopTyping := svc.typing(ctx, chatID)
	defer stopTyping()
	started := time.Now()
	err := call()
	return time.Since(started).Round(100 * time.Millisecond), err
}

func (svc *Service) save(o *Order) {
	data, err := json.Marshal(o)
	if err != nil {
		svc.log.Error("marshal order failed", "order", o.ref(), "impact", "change not saved", "err", err)
		return
	}
	id, err := svc.st.SaveOrder(o.ID, o.ChatID, o.CreatedAt, data)
	if err != nil {
		svc.log.Error("store: save order failed", "order", o.ref(), "impact", "change lost on restart", "err", err)
		return
	}
	o.ID = id
}

// typing shows "typing…" until the returned func is called.
func (svc *Service) typing(ctx context.Context, chatID string) (stop func()) {
	done := make(chan struct{})
	log := svc.log // svc.log changes when the next event starts
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			if err := svc.msg.Typing(ctx, chatID); err != nil {
				log.Debug("typing indicator failed", "err", err)
			}
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return func() { close(done) }
}

func (svc *Service) react(ctx context.Context, chatID, msgID, emoji string) {
	if err := svc.msg.React(ctx, chatID, msgID, emoji); err != nil {
		svc.log.Error("react failed", "chat", chatID, "msg", msgID, "emoji", emoji, "impact", "sender got no feedback", "err", err)
	}
}

func (svc *Service) send(ctx context.Context, chatID, text string) {
	if _, err := svc.msg.SendText(ctx, chatID, text); err != nil {
		svc.log.Error("send failed", "chat", chatID, "impact", "reply not delivered", "err", err)
	}
}

func (svc *Service) reason(m Message, why string) {
	if len(svc.reasons) >= maxReasons {
		clear(svc.reasons)
	}
	svc.reasons[msgKey(m.ChatID, m.MsgID)] = why
}

// msgKey identifies a message across chats.
func msgKey(chatID, msgID string) string { return chatID + "/" + msgID }

// failLoud is fail for problems people must see now: it also posts why.
func (svc *Service) failLoud(ctx context.Context, m Message, why string) {
	svc.fail(ctx, m, why)
	svc.send(ctx, m.ChatID, why)
}

// fail reacts 🤔 and remembers why, for a "?" reply. For a quiet message it
// only logs.
func (svc *Service) fail(ctx context.Context, m Message, why string) {
	if m.quiet {
		svc.log.Debug("not applied, quietly", "why", why)
		return
	}
	svc.log.Warn("not applied", "why", why)
	svc.reason(m, why)
	svc.react(ctx, m.ChatID, m.MsgID, ReactHuh)
}

// ref names an order in logs: its restaurant and stored id, e.g. "Costa#3".
func (o *Order) ref() string { return fmt.Sprintf("%s#%d", o.Restaurant, o.ID) }

// scope makes svc.log carry attrs (and the event kind) until the returned func
// runs, so every line logged while handling one event can be grouped. It also
// turns a panic into an ERROR line with the stack, so one bad message doesn't
// stop the bot. Call it with the mutex held: defer svc.scope(...)().
func (svc *Service) scope(event string, attrs ...any) func() {
	svc.log = svc.base.With(append([]any{"event", event}, attrs...)...)
	return func() {
		if p := recover(); p != nil {
			svc.log.Error("panic", "panic", fmt.Sprint(p), "impact", "event dropped", "stack", string(debug.Stack()))
		}
		svc.log = svc.base
	}
}
