// Package bot is the platform-independent core: orders, merging, the split,
// payments and the daily jobs. Chat platforms talk to it through Chat and
// by calling HandleMessage / HandleReaction / Tick.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"math/rand/v2"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reactions the bot uses. All exist in Telegram's reaction set.
const (
	ReactOK   = "👍" // understood and applied; also the "I paid" reaction on the split
	ReactHuh  = "🤔" // not understood / not allowed / LLM unavailable: nothing changed
	ReactLook = "👀" // applied, but something needs attention
	// Orders never split are deleted retention after opening; settled ones
	// settledFor after settling.
	retention  = 7 * 24 * time.Hour
	settledFor = 2 * 24 * time.Hour
	maxReasons = 500
)

// Config wires the service.
type Config struct {
	Chat        Chat
	Model       Model
	Store       Store
	BotUsername string
	Location    *time.Location // for reminders; default Africa/Cairo
	Now         func() time.Time
	Rand        *rand.Rand
	Log         *slog.Logger
	// DevImpersonate lets one account play several people for testing:
	// "as ali: add 1 pepsi" is handled as if Ali sent "add 1 pepsi", and
	// "as ali: paid" / "as ali: unpaid" act like Ali's 👍 on the latest split.
	DevImpersonate bool
	// DefaultCutoff closes orders that were opened without a cutoff time
	// (default 30 minutes after opening).
	DefaultCutoff time.Duration
}

var impersonation = regexp.MustCompile(`(?is)^\s*as\s+([^:\n]{1,40}):\s*(.*)$`)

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
	reasons       map[string]string            // chat/msg -> why the bot reacted 🤔
	pending       map[string]*pendingChoice    // chat/question msg -> message waiting for "which order?"
	nextReminder  time.Time
}

// New creates a bot and loads stored orders.
func New(c Config) (*Service, error) {
	b := &Service{msg: c.Chat, llm: c.Model, st: c.Store, username: c.BotUsername, loc: c.Location,
		now: c.Now, rnd: c.Rand, log: c.Log, dev: c.DevImpersonate, defaultCutoff: c.DefaultCutoff,
		members: map[string]map[string]Member{}, reasons: map[string]string{}, pending: map[string]*pendingChoice{}}
	if b.loc == nil {
		loc, err := time.LoadLocation("Africa/Cairo")
		if err != nil {
			return nil, err
		}
		b.loc = loc
	}
	if b.now == nil {
		b.now = time.Now
	}
	if b.defaultCutoff <= 0 {
		b.defaultCutoff = 30 * time.Minute
	}
	if b.rnd == nil {
		b.rnd = rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 1))
	}
	if b.log == nil {
		b.log = slog.Default()
	}
	b.base = b.log
	stored, err := b.st.LoadOrders()
	if err != nil {
		return nil, err
	}
	for id, data := range stored {
		o := &Order{}
		if err := json.Unmarshal(data, o); err != nil {
			b.log.Error("stored order unreadable, skipped", "order_id", id, "err", err)
			continue
		}
		o.ID = id
		if o.Status == StatusSplit { // split before initiators were marked paid
			markInitiatorPaid(o.InitiatorID, o.Shares)
		}
		b.orders = append(b.orders, o)
	}
	sort.Slice(b.orders, func(i, j int) bool { return b.orders[i].ID < b.orders[j].ID })
	if err := b.loadRequests(); err != nil {
		return nil, err
	}
	sort.Slice(b.requests, func(i, j int) bool { return b.requests[i].ID < b.requests[j].ID })
	b.log.Info("state loaded", "orders", len(b.orders), "requests", len(b.requests))
	return b, nil
}

// HandleMessage handles one incoming message.
func (b *Service) HandleMessage(ctx context.Context, m Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.scope("message", "chat", m.ChatID, "msg", m.MsgID)()
	if m.Private || m.From.ID == "" {
		return
	}
	b.log.Debug("message in", "photo", m.ImageID != "", "to_bot", m.MentionsBot || m.ReplyToBot,
		"reply_to", m.ReplyToMsgID, "chars", len([]rune(m.Text)))
	if b.dev {
		if p := impersonation.FindStringSubmatch(m.Text); p != nil {
			name := clean(p[1])
			m.From = Member{ID: "dev:" + norm(name), Name: name}
			m.Text = p[2]
			b.log.Info("dev: acting as someone else", "as", m.From.ID)
			if cmd := norm(m.Text); cmd == "paid" || cmd == "unpaid" {
				b.remember(m.ChatID, m.From)
				for i := len(b.orders) - 1; i >= 0; i-- {
					if o := b.orders[i]; o.ChatID == m.ChatID && o.Status == StatusSplit {
						b.reaction(ctx, Reaction{ChatID: m.ChatID, MsgID: o.SplitMsgID, From: m.From, Emoji: ReactOK, Added: cmd == "paid"})
						break
					}
				}
				return
			}
		}
		// "remind" (or "as <name>: remind") sends this chat's payment and
		// Instapay reminders now, without changing when the next ones go out.
		if norm(m.Text) == "remind" {
			b.log.Info("dev: reminders requested")
			orders := b.remindChat(ctx, m.ChatID)
			if !b.remindRequestsNow(ctx, m.ChatID) && !orders {
				b.send(ctx, m.ChatID, "Nobody owes anything here, so there's no reminder to send.")
			}
			return
		}
	}
	b.remember(m.ChatID, m.From)

	text := strings.TrimSpace(m.Text)
	if text == "?" && m.ReplyToMsgID != "" {
		if r, ok := b.reasons[m.ChatID+"/"+m.ReplyToMsgID]; ok {
			b.log.Info("explained a failure", "about_msg", m.ReplyToMsgID)
			b.send(ctx, m.ChatID, r)
		}
		return
	}
	if b.answerChoice(ctx, m) {
		return
	}
	if b.handleInstapay(ctx, m) {
		return
	}
	if m.ImageID != "" {
		b.handleImage(ctx, m, nil)
		return
	}
	if rl, ok := parseList(m.Text); ok {
		b.handleList(ctx, m, rl, nil)
		return
	}
	active := b.active(m.ChatID)
	if text == "" {
		return
	}
	if !m.MentionsBot && !m.ReplyToBot {
		if len(active) == 0 || !looksLikeOrder(text, b.activeItems(active)) {
			b.log.Debug("ignored: chatter", "active_orders", len(active))
			return // chatter: not worth an LLM call
		}
	}

	in, err := b.interpret(ctx, m, b.context(m, active))
	if err != nil {
		b.fail(ctx, m, "I couldn't reach the language model. Please send it again in a bit.")
		return
	}
	b.apply(ctx, m, in, active, nil)
}

func (b *Service) interpret(ctx context.Context, m Message, c Context) (Interpretation, error) {
	stopTyping := b.typing(ctx, m.ChatID)
	started := time.Now()
	in, err := b.llm.Interpret(ctx, c)
	took := time.Since(started).Round(100 * time.Millisecond)
	stopTyping()
	if err != nil {
		b.log.Error("llm failed", "took", took, "impact", "message not handled, sender saw 🤔", "err", err)
		return in, err
	}
	b.log.Info("interpreted", "intent", in.Intent, "confident", in.Confident, "order_ref", in.OrderRef,
		"lines", len(in.Lines), "ops", len(in.Ops), "prices", len(in.Prices), "took", took)
	return in, nil
}

// handleList handles a "<Restaurant> order [cutoff]:" list. It opens the order
// if needed and reads known lines itself; only unknown lines go to the LLM.
// forced is the order picked in answer to "which order?" (or nil).
func (b *Service) handleList(ctx context.Context, m Message, rl rawList, forced *Order) {
	original := rl
	var expanded []string
	for _, l := range rl.Lines {
		expanded = append(expanded, expandVariants(l)...)
	}
	rl.Lines = expanded
	name := b.canonicalRestaurant(rl.Restaurant)
	active := b.active(m.ChatID)
	o := forced
	if o == nil {
		o = b.byReply(m, active)
	}
	if o == nil {
		var same []*Order
		for _, x := range active {
			if norm(x.Restaurant) == norm(name) {
				same = append(same, x)
			}
		}
		switch len(same) {
		case 0:
		case 1:
			o = same[0]
		default:
			b.askWhichOrder(ctx, &pendingChoice{msg: m, kind: "list", list: original, orders: same})
			return
		}
	}
	if o != nil && o.Status != StatusOpen {
		b.fail(ctx, m, fmt.Sprintf("The %s order is already closed.", o.Restaurant))
		return
	}

	known := b.lookup(name, o)
	lines := make([]ItemLine, len(rl.Lines))
	var unknown []int
	for i, raw := range rl.Lines {
		if l, ok := parseLine(raw, known); ok {
			lines[i] = l
		} else {
			unknown = append(unknown, i)
		}
	}
	phrases := map[string]string{}
	if len(unknown) > 0 {
		var sb strings.Builder
		sb.WriteString(name + " order:\n")
		for _, i := range unknown {
			sb.WriteString(rl.Lines[i] + "\n")
		}
		c := b.context(Message{Text: sb.String()}, active)
		if o == nil {
			c.Orders = append(c.Orders, OrderContext{Ref: name, Status: StatusOpen, Lines: []CombinedLine{}})
			c.Orders[len(c.Orders)-1].KnownItems, _ = b.st.Items(name)
			c.Orders[len(c.Orders)-1].Aliases, _ = b.st.Aliases(name)
		}
		in, err := b.interpret(ctx, m, c)
		if err != nil {
			b.fail(ctx, m, "I couldn't reach the language model. Please send it again in a bit.")
			return
		}
		if len(in.Lines) == 0 || (!in.Confident && len(in.Lines) != len(unknown)) {
			b.log.Warn("llm misread list", "unknown_lines", len(unknown), "llm_lines", len(in.Lines), "confident", in.Confident)
			b.fail(ctx, m, "I couldn't read some lines of that list.")
			return
		}
		if len(in.Lines) == len(unknown) {
			for j, i := range unknown {
				lines[i] = in.Lines[j]
				learnPhrase(rl.Lines[i], in.Lines[j], phrases)
			}
		} else { // the LLM merged or split lines: use its reading, but don't learn from it
			b.log.Debug("llm merged or split list lines", "unknown_lines", len(unknown), "llm_lines", len(in.Lines))
			var merged []ItemLine
			for i, l := range lines {
				if l.Item != "" || !contains(unknown, i) {
					merged = append(merged, l)
				}
			}
			lines = append(merged, in.Lines...)
		}
	}

	opened := o == nil
	if o == nil {
		o = b.newOrder(m, name)
	}
	if rl.HasCutoff {
		o.ClosesAt = cutoffTime(b.now(), b.loc, rl.Hour, rl.Min)
	}
	if o.Phrases == nil {
		o.Phrases = map[string]string{}
	}
	for k, v := range phrases {
		o.Phrases[k] = v
	}
	reaction := ReactOK
	if o.mergeList(lines, m.From, b.resolver(o.ChatID)) {
		reaction = ReactLook
		b.reason(m, "I kept lines from other people that your list left out. They can remove their own lines.")
	}
	b.save(o)
	if opened {
		b.log.Info("order opened", "order", o.ref(), "via", "list", "closes", closesLog(o, b.defaultCutoff))
	}
	b.log.Info("list applied", "order", o.ref(), "list_lines", len(lines), "read_by_llm", len(unknown),
		"order_lines", len(o.Lines), "kept_others", reaction == ReactLook)
	b.react(ctx, m.ChatID, m.MsgID, reaction)
}

// lookup returns known phrases for a restaurant (phraseKey -> item): learned
// official names and aliases, then this order's own phrases (which win, so an
// order keeps using the same spelling).
func (b *Service) lookup(restaurant string, o *Order) map[string]string {
	m := map[string]string{}
	items, _ := b.st.Items(restaurant)
	for _, it := range items {
		m[phraseKey(it)] = it
	}
	aliases, _ := b.st.Aliases(restaurant)
	for k, v := range aliases {
		m[phraseKey(k)] = v
	}
	if o != nil {
		for k, v := range o.Phrases {
			m[k] = v
		}
		for _, l := range o.Lines {
			m[phraseKey(l.Item)] = l.Item
		}
	}
	return m
}

func (b *Service) activeItems(active []*Order) []string {
	var out []string
	for _, o := range active {
		for _, l := range o.Lines {
			out = append(out, l.Item)
		}
		items, _ := b.st.Items(o.Restaurant)
		out = append(out, items...)
		aliases, _ := b.st.Aliases(o.Restaurant)
		for k := range aliases {
			out = append(out, k)
		}
	}
	return out
}

func (b *Service) canonicalRestaurant(name string) string {
	name = clean(name)
	known, _ := b.st.Restaurants()
	for _, k := range known {
		if norm(k) == norm(name) {
			return k
		}
	}
	for _, o := range b.orders {
		if norm(o.Restaurant) == norm(name) {
			return o.Restaurant
		}
	}
	return name
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// forced is the order picked in answer to "which order?" (or nil).
func (b *Service) apply(ctx context.Context, m Message, in Interpretation, active []*Order, forced *Order) {
	if in.Intent == IntentNone || in.Intent == "" {
		b.log.Debug("nothing to do", "intent", in.Intent)
		return
	}
	if in.Intent == IntentOpenOrder && !m.MentionsBot && !m.ReplyToBot {
		// Opening needs a mention, so chatter about food never opens an order.
		b.fail(ctx, m, fmt.Sprintf("To start an order, mention me (\"@%s order from Lamada\") or send the list (\"Lamada order:\" and the items below it).", b.username))
		return
	}
	if !in.Confident {
		b.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
		return
	}

	switch in.Intent {
	case IntentOpenOrder:
		b.open(ctx, m, in)
		return
	case IntentIdentity:
		name := clean(in.Identity)
		if name == "" {
			b.fail(ctx, m, "I didn't catch the name.")
			return
		}
		if err := b.st.LinkName(m.ChatID, name, m.From.ID); err != nil {
			b.log.Error("store: link name failed", "impact", "identity not saved", "err", err)
			b.fail(ctx, m, "I couldn't save that.")
			return
		}
		b.log.Info("identity linked")
		b.react(ctx, m.ChatID, m.MsgID, ReactOK)
		return
	}

	o, candidates := forced, []*Order(nil)
	if o == nil {
		o, candidates = b.route(m, in, active)
	}
	if o == nil {
		if len(candidates) > 1 {
			b.askWhichOrder(ctx, &pendingChoice{msg: m, kind: "message", in: in, orders: candidates})
		} else {
			b.log.Debug("no order fits", "intent", in.Intent, "order_ref", in.OrderRef, "active_orders", len(active))
			b.fail(ctx, m, "There's no open order for that. Start one with a list like \"Costa order:\" or by mentioning me.")
		}
		return
	}
	resolve := b.resolver(o.ChatID)
	initiatorOnly := map[string]bool{IntentClose: true, IntentCancel: true, IntentSetPrices: true,
		IntentSetTotal: true, IntentRename: true, IntentMerge: true}
	if initiatorOnly[in.Intent] && m.From.ID != o.InitiatorID {
		b.fail(ctx, m, fmt.Sprintf("Only %s, who started the %s order, can do that.", o.InitiatorName, o.Restaurant))
		return
	}

	switch in.Intent {
	case IntentOrderList, IntentOrderChanges:
		if o.Status != StatusOpen {
			b.fail(ctx, m, fmt.Sprintf("The %s order is already closed.", o.Restaurant))
			return
		}
		reaction := ReactOK
		if in.Intent == IntentOrderList {
			if len(in.Lines) == 0 {
				b.fail(ctx, m, "I couldn't read any items in that list.")
				return
			}
			if o.mergeList(in.Lines, m.From, resolve) {
				reaction = ReactLook
				b.reason(m, "I kept lines from other people that your list left out. They can remove their own lines.")
			}
		} else {
			before, _ := json.Marshal(o.Lines)
			edits := len(o.Edits)
			if len(in.Ops) == 0 || !o.applyOps(in.Ops, m.From, resolve) {
				var restored []*Line
				_ = json.Unmarshal(before, &restored)
				o.Lines, o.Edits = restored, o.Edits[:edits]
				b.log.Debug("ops didn't match the order", "order", o.ref(), "ops", len(in.Ops))
				b.fail(ctx, m, "I couldn't match that to the order (which item, or whose?).")
				return
			}
		}
		b.save(o)
		b.log.Info("order changed", "order", o.ref(), "intent", in.Intent, "lines", len(o.Lines), "kept_others", reaction == ReactLook)
		b.react(ctx, m.ChatID, m.MsgID, reaction)

	case IntentClose:
		if o.Status != StatusOpen {
			b.fail(ctx, m, fmt.Sprintf("The %s order is already closed.", o.Restaurant))
			return
		}
		if len(o.Lines) == 0 {
			b.fail(ctx, m, fmt.Sprintf("The %s order is empty.", o.Restaurant))
			return
		}
		b.close(ctx, o, "initiator")

	case IntentCancel:
		if o.Status != StatusOpen && o.Status != StatusClosed {
			b.fail(ctx, m, "That order can't be cancelled any more.")
			return
		}
		o.Status = StatusCancelled
		b.save(o)
		b.log.Info("order cancelled", "order", o.ref(), "by", "initiator")
		b.react(ctx, m.ChatID, m.MsgID, ReactOK)

	case IntentRename, IntentMerge:
		if o.Status != StatusOpen && o.Status != StatusClosed {
			b.fail(ctx, m, "The split is already posted.")
			return
		}
		if !b.renameOrMerge(o, in) {
			b.fail(ctx, m, "I couldn't find those line numbers.")
			return
		}
		b.save(o)
		b.log.Info("order lines edited", "order", o.ref(), "intent", in.Intent)
		b.refreshSummary(ctx, o)
		b.react(ctx, m.ChatID, m.MsgID, ReactOK)

	case IntentSetPrices, IntentSetTotal:
		if o.Status != StatusClosed && o.Status != StatusSplit {
			b.fail(ctx, m, fmt.Sprintf("Close the %s order first, then send prices.", o.Restaurant))
			return
		}
		lines := o.combined()
		for _, p := range in.Prices {
			if p.Line < 1 || p.Line > len(lines) || p.UnitPrice < 0 {
				b.fail(ctx, m, fmt.Sprintf("There is no line %d.", p.Line))
				return
			}
		}
		if o.Prices == nil {
			o.Prices = PriceMap{}
		}
		for _, p := range in.Prices {
			o.Prices[lines[p.Line-1].key] = big.NewRat(piasters(p.UnitPrice), 1)
		}
		if in.Total > 0 {
			o.Total, o.Delivery = piasters(in.Total), piasters(in.Delivery)
		}
		b.save(o)
		missing := missingPrices(o)
		b.log.Info("prices set", "order", o.ref(), "priced", len(in.Prices), "missing", len(missing), "has_total", o.Total > 0)
		if len(missing) > 0 {
			if in.Total > 0 {
				b.fail(ctx, m, "Prices are still missing for lines "+joinInts(missing)+".")
			} else {
				b.react(ctx, m.ChatID, m.MsgID, ReactOK)
			}
			return
		}
		if o.Total <= 0 {
			b.react(ctx, m.ChatID, m.MsgID, ReactOK)
			return
		}
		o.Notes = nil
		if err := b.postSplit(ctx, o, true); err != nil {
			b.log.Warn("split failed", "order", o.ref(), "err", err)
			b.fail(ctx, m, "I couldn't split it: "+err.Error()+".")
			return
		}
		b.react(ctx, m.ChatID, m.MsgID, ReactOK)

	default:
		b.log.Error("unhandled intent", "intent", in.Intent, "impact", "sender saw 🤔")
		b.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
	}
}

func (b *Service) open(ctx context.Context, m Message, in Interpretation) {
	name := clean(in.Restaurant)
	if name == "" {
		b.fail(ctx, m, "Which restaurant?")
		return
	}
	o := b.newOrder(m, b.canonicalRestaurant(name))
	if in.CloseInMinutes > 0 {
		o.ClosesAt = o.CreatedAt.Add(time.Duration(in.CloseInMinutes) * time.Minute)
	} else if c := cutoffRe.FindStringSubmatch("by " + in.Cutoff); c != nil {
		var h, mi int
		fmt.Sscan(c[1], &h)
		fmt.Sscan(c[2], &mi)
		o.ClosesAt = cutoffTime(b.now(), b.loc, h, mi)
	} else if in.Cutoff != "" {
		b.log.Warn("cutoff not understood, using the default", "cutoff", in.Cutoff, "default", b.defaultCutoff)
	}
	b.save(o)
	b.log.Info("order opened", "order", o.ref(), "via", "mention", "closes", closesLog(o, b.defaultCutoff))
	b.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// newOrder opens an order; the sender of m is the initiator.
func (b *Service) newOrder(m Message, restaurant string) *Order {
	o := &Order{ChatID: m.ChatID, Restaurant: restaurant, InitiatorID: m.From.ID, InitiatorName: m.From.Name,
		StartMsgID: m.MsgID, Status: StatusOpen, CreatedAt: b.now()}
	b.orders = append(b.orders, o)
	return o
}

// close closes o and posts its summary. by is who closed it, for the log.
func (b *Service) close(ctx context.Context, o *Order, by string) {
	o.Status = StatusClosed
	o.ClosedAt = b.now()
	id, err := b.msg.SendText(ctx, o.ChatID, summaryText(o, b.resolver(o.ChatID)))
	if err != nil {
		b.log.Error("send summary failed", "order", o.ref(), "impact", "order closed but nobody was shown the summary", "err", err)
	}
	o.SummaryMsgID = id
	b.save(o)
	b.log.Info("order closed", "order", o.ref(), "by", by, "lines", len(o.Lines), "summary_msg", id)
}

func (b *Service) refreshSummary(ctx context.Context, o *Order) {
	if o.SummaryMsgID == "" {
		return
	}
	if err := b.msg.EditText(ctx, o.ChatID, o.SummaryMsgID, summaryText(o, b.resolver(o.ChatID))); err != nil {
		b.log.Error("edit summary failed", "order", o.ref(), "impact", "summary shows old lines", "err", err)
	}
}

func (b *Service) renameOrMerge(o *Order, in Interpretation) bool {
	lines := o.combined()
	at := func(n int) *combinedLine {
		if n < 1 || n > len(lines) {
			return nil
		}
		return lines[n-1]
	}
	if in.Intent == IntentRename {
		c, to := at(in.RenameLine), clean(in.RenameTo)
		if c == nil || to == "" {
			return false
		}
		for _, l := range c.lines {
			l.Item = to
		}
		if p, ok := o.Prices[c.key]; ok {
			delete(o.Prices, c.key)
			o.Prices[norm(to)] = p
		}
		return true
	}
	from, into := at(in.MergeFrom), at(in.MergeInto)
	if from == nil || into == nil || from == into {
		return false
	}
	for _, l := range from.lines {
		l.Item = into.Item
	}
	delete(o.Prices, from.key)
	return true
}

func missingPrices(o *Order) []int {
	var out []int
	for _, c := range o.combined() {
		if _, ok := o.Prices[c.key]; !ok {
			out = append(out, c.N)
		}
	}
	return out
}

// postSplit computes the shares and posts (or edits) the split message. With
// learnNames, the first split also stores the order's item names (used for
// typed prices; receipts teach official names instead).
func (b *Service) postSplit(ctx context.Context, o *Order, learnNames bool) error {
	shares, err := b.computeShares(o)
	if err != nil {
		return err
	}
	old := map[string]*Share{}
	for _, s := range o.Shares {
		old[s.Key] = s
	}
	for _, s := range shares {
		if p, ok := old[s.Key]; ok {
			s.Paid, s.Reminders = p.Paid, p.Reminders
		}
	}
	markInitiatorPaid(o.InitiatorID, shares)
	o.Shares = shares
	first := o.Status != StatusSplit
	o.Status = StatusSplit
	if first {
		id, err := b.msg.SendText(ctx, o.ChatID, splitText(o))
		if err != nil {
			b.log.Error("send split failed", "order", o.ref(), "impact", "split not posted", "err", err)
			return fmt.Errorf("sending failed")
		}
		o.SplitMsgID = id
		if learnNames {
			b.learn(o)
		}
	} else if err := b.msg.EditText(ctx, o.ChatID, o.SplitMsgID, splitText(o)); err != nil {
		b.log.Error("edit split failed", "order", o.ref(), "impact", "split message shows old amounts", "err", err)
	}
	b.save(o)
	event := "split updated"
	if first {
		event = "split posted"
	}
	b.log.Info(event, "order", o.ref(), "shares", len(o.Shares), "unpaid", unpaid(o), "split_msg", o.SplitMsgID)
	return nil
}

func (b *Service) computeShares(o *Order) ([]*Share, error) {
	resolve := b.resolver(o.ChatID)
	type person struct {
		share *Share
		own   *big.Rat
	}
	var people []*person
	byKey := map[string]*person{}
	get := func(key, name, account string) *person {
		if p, ok := byKey[key]; ok {
			return p
		}
		p := &person{share: &Share{Key: key, Name: name, AccountID: account}, own: new(big.Rat)}
		if m, ok := b.members[o.ChatID][account]; ok {
			p.share.Username = m.Username
		}
		byKey[key] = p
		people = append(people, p)
		return p
	}
	for _, l := range o.Lines {
		unit, ok := o.Prices[norm(l.Item)]
		if !ok {
			return nil, fmt.Errorf("no price for %s", l.Item)
		}
		if len(l.Names) == 0 {
			p := get("a:"+l.OwnerID, l.OwnerName, l.OwnerID)
			p.own.Add(p.own, new(big.Rat).Mul(unit, big.NewRat(int64(l.Qty), 1)))
			continue
		}
		for i, part := range lineShares(l, unit) {
			n := l.Names[i]
			id := resolve(n.Name)
			key := "n:" + norm(n.Name)
			if id != "" {
				key = "a:" + id
			}
			p := get(key, n.Name, id)
			p.own.Add(p.own, part)
		}
	}
	own := make([]*big.Rat, len(people))
	for i, p := range people {
		own[i] = p.own
	}
	amounts, err := splitAmounts(own, o.Total, o.Delivery)
	if err != nil {
		return nil, err
	}
	var out []*Share
	for i, p := range people {
		if p.own.Sign() > 0 {
			p.share.Amount = amounts[i]
			out = append(out, p.share)
		}
	}
	return out, nil
}

// learn stores the restaurant, its item names, and aliases from renamed items.
func (b *Service) learn(o *Order) {
	var items []string
	aliases := map[string]string{}
	for _, c := range o.combined() {
		items = append(items, c.Item)
		for _, l := range c.lines {
			if l.Original != "" && norm(l.Original) != c.key {
				aliases[l.Original] = c.Item
			}
		}
	}
	if err := b.st.Learn(o.Restaurant, items, aliases); err != nil {
		b.log.Error("store: learn items failed", "order", o.ref(), "impact", "item names not remembered", "err", err)
	}
}

// HandleReaction handles 👍 added to / removed from a split message.
func (b *Service) HandleReaction(ctx context.Context, r Reaction) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.scope("reaction", "chat", r.ChatID, "msg", r.MsgID)()
	b.log.Debug("reaction in", "emoji", r.Emoji, "added", r.Added)
	b.reaction(ctx, r)
}

func (b *Service) reaction(ctx context.Context, r Reaction) {
	if r.From.ID == "" {
		return
	}
	b.remember(r.ChatID, r.From)
	if b.closeRequest(r) {
		return
	}
	if r.Emoji != ReactOK || b.reminderPaid(ctx, r) {
		return
	}
	var o *Order
	for _, x := range b.orders {
		if x.ChatID == r.ChatID && x.SplitMsgID == r.MsgID && x.Status == StatusSplit {
			o = x
		}
	}
	if o == nil {
		return
	}
	if s := b.shareFor(o, r.From); s != nil {
		b.setPaid(ctx, o, s, r.Added, "split")
	} else {
		b.log.Warn("thumbs-up matched no share", "order", o.ref(), "from", r.From.ID,
			"impact", "payment not recorded; the person may need to say \"I'm <name>\"")
	}
}

func (b *Service) shareFor(o *Order, m Member) *Share {
	for _, s := range o.Shares {
		if s.AccountID == m.ID {
			return s
		}
	}
	links, _ := b.st.NameLinks(o.ChatID)
	var match *Share
	for _, s := range o.Shares {
		if s.AccountID != "" {
			continue
		}
		if links[norm(s.Name)] == m.ID || nameMatches(norm(s.Name), m) {
			if match != nil {
				return nil // ambiguous
			}
			match = s
		}
	}
	if match != nil {
		match.AccountID, match.Username = m.ID, m.Username
	}
	return match
}

// Tick runs the timed jobs: auto-close, the daily reminder, Instapay
// reminders, and deleting settled or expired orders.
// Call it every few seconds.
func (b *Service) Tick(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.scope("tick")()
	now := b.now()

	for _, o := range b.orders {
		if o.Status != StatusOpen {
			continue
		}
		closesAt := o.ClosesAt
		if closesAt.IsZero() { // no cutoff given: the configured default
			closesAt = o.CreatedAt.Add(b.defaultCutoff)
		}
		if now.Before(closesAt) {
			continue
		}
		if len(o.Lines) == 0 {
			o.Status = StatusCancelled
			b.save(o)
			b.log.Info("order cancelled", "order", o.ref(), "by", "cutoff", "reason", "empty at cutoff", "chat", o.ChatID)
			continue
		}
		b.close(ctx, o, "cutoff")
	}

	if b.nextReminder.IsZero() {
		b.nextReminder = b.pickReminder(now)
		b.log.Info("next payment reminder", "at", b.nextReminder)
	}
	if !now.Before(b.nextReminder) {
		b.remind(ctx)
		d := now.In(b.loc).AddDate(0, 0, 1)
		b.nextReminder = b.pickReminder(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, b.loc))
		b.log.Info("next payment reminder", "at", b.nextReminder)
	}

	b.remindRequests(ctx, now)

	kept := b.orders[:0]
	for _, o := range b.orders {
		// Start (or, after an undone payment, stop) the settled clock.
		if s := settled(o); s == o.SettledAt.IsZero() {
			if s {
				o.SettledAt = now
				b.log.Info("order settled", "order", o.ref(), "status", o.Status, "delete_at", now.Add(settledFor))
			} else {
				o.SettledAt = time.Time{}
				b.log.Info("order unsettled", "order", o.ref(), "reason", "a payment was undone")
			}
			b.save(o)
		}
		if expired(o, now) {
			if err := b.st.DeleteOrder(o.ID); err != nil {
				b.log.Error("store: delete order failed", "order", o.ref(), "impact", "kept past retention, will retry", "err", err)
				kept = append(kept, o)
				continue
			}
			b.log.Info("order deleted", "order", o.ref(), "status", o.Status, "reason", "retention")
			continue
		}
		kept = append(kept, o)
	}
	b.orders = kept
}

// markInitiatorPaid marks the initiator's own share paid: they paid the
// restaurant, so they don't owe themselves.
func markInitiatorPaid(initiatorID string, shares []*Share) {
	for _, s := range shares {
		if s.AccountID != "" && s.AccountID == initiatorID {
			s.Paid = true
		}
	}
}

// expired orders are deleted: settled ones settledFor after settling, open
// and closed ones that never got split retention after opening.
func expired(o *Order, now time.Time) bool {
	switch {
	case !o.SettledAt.IsZero():
		return now.Sub(o.SettledAt) >= settledFor
	case o.Status == StatusOpen, o.Status == StatusClosed:
		return now.Sub(o.CreatedAt) >= retention
	}
	return false
}

// settled orders are done with: cancelled, or split and everyone has paid.
// They are deleted settledFor after settling (see docs/data-retention.md).
func settled(o *Order) bool {
	return o.Status == StatusCancelled || (o.Status == StatusSplit && !owes(o))
}

func owes(o *Order) bool {
	if o.Status != StatusSplit {
		return false
	}
	for _, s := range o.Shares {
		if !s.Paid {
			return true
		}
	}
	return false
}

// pickReminder picks a random time between 10:00 and 19:00 (bot location),
// today if still ahead of after, otherwise tomorrow.
func (b *Service) pickReminder(after time.Time) time.Time {
	day := after.In(b.loc)
	for i := 0; ; i++ {
		d := day.AddDate(0, 0, i)
		start := time.Date(d.Year(), d.Month(), d.Day(), 10, 0, 0, 0, b.loc)
		t := start.Add(time.Duration(b.rnd.Int64N(int64(9 * time.Hour))))
		if t.After(after) {
			return t
		}
	}
}

// remind sends the daily payment reminder to every chat where someone owes.
func (b *Service) remind(ctx context.Context) {
	seen := map[string]bool{}
	for _, o := range b.orders {
		if owes(o) && !seen[o.ChatID] {
			seen[o.ChatID] = true
			b.remindChat(ctx, o.ChatID)
		}
	}
}

// remindChat sends one chat its payment reminder, listing every order there
// that someone still owes on. It reports whether there was anything to send.
func (b *Service) remindChat(ctx context.Context, chatID string) bool {
	var owing []*Order
	for _, o := range b.orders {
		if o.ChatID == chatID && owes(o) {
			owing = append(owing, o)
		}
	}
	if len(owing) == 0 {
		return false
	}
	text, listed := reminderText(owing, b.initiator)
	id, err := b.msg.SendText(ctx, chatID, text)
	if err != nil {
		b.log.Error("send payment reminder failed", "chat", chatID, "orders", len(owing), "impact", "no reminder today", "err", err)
		return true
	}
	b.log.Info("payment reminder sent", "chat", chatID, "orders", len(owing), "unpaid", len(listed), "reminder_msg", id)
	for _, s := range listed {
		s.Reminders = append(s.Reminders, id)
	}
	for _, o := range owing {
		b.save(o)
	}
	return true
}

// reminderPaid handles a 👍 added to (or removed from) a payment reminder: it
// marks paid (or unpaid) every share of the reactor's that the reminder
// listed. It reports whether the message was a payment reminder.
func (b *Service) reminderPaid(ctx context.Context, r Reaction) bool {
	found, matched := false, false
	for _, o := range b.orders {
		if o.ChatID != r.ChatID || o.Status != StatusSplit {
			continue
		}
		listed := false
		for _, s := range o.Shares {
			listed = listed || slices.Contains(s.Reminders, r.MsgID)
		}
		if !listed {
			continue
		}
		found = true
		if s := b.shareFor(o, r.From); s != nil && slices.Contains(s.Reminders, r.MsgID) {
			b.setPaid(ctx, o, s, r.Added, "reminder")
			matched = true
		}
	}
	if found && !matched {
		b.log.Warn("thumbs-up matched no share", "from", r.From.ID,
			"impact", "payment not recorded; the person may need to say \"I'm <name>\"")
	}
	return found
}

// setPaid marks a share paid or unpaid and updates the split message. The
// initiator's share stays paid: they paid the restaurant.
// via says which message the 👍 was on, for the log.
func (b *Service) setPaid(ctx context.Context, o *Order, s *Share, paid bool, via string) {
	if s.Paid == paid || s.AccountID == o.InitiatorID {
		return
	}
	s.Paid = paid
	b.save(o)
	event := "marked paid"
	if !paid {
		event = "marked unpaid"
	}
	b.log.Info(event, "order", o.ref(), "share", s.Key, "via", via, "unpaid", unpaid(o))
	if err := b.msg.EditText(ctx, o.ChatID, o.SplitMsgID, splitText(o)); err != nil {
		b.log.Error("edit split failed", "order", o.ref(), "impact", "split message shows old payments", "err", err)
	}
}

func unpaid(o *Order) int {
	n := 0
	for _, s := range o.Shares {
		if !s.Paid {
			n++
		}
	}
	return n
}

// --- helpers ---

// initiator names who started o (and paid the restaurant): their @username
// when the bot has seen it, else their display name.
func (b *Service) initiator(o *Order) string {
	if m, ok := b.members[o.ChatID][o.InitiatorID]; ok && m.Username != "" {
		return "@" + m.Username
	}
	return o.InitiatorName
}

func (b *Service) active(chatID string) []*Order {
	var out []*Order
	for _, o := range b.orders {
		if o.ChatID == chatID && (o.Status == StatusOpen || o.Status == StatusClosed) {
			out = append(out, o)
		}
	}
	return out
}

func (b *Service) byReply(m Message, orders []*Order) *Order {
	if m.ReplyToMsgID == "" {
		return nil
	}
	for _, o := range orders {
		if o.StartMsgID == m.ReplyToMsgID || o.SummaryMsgID == m.ReplyToMsgID {
			return o
		}
	}
	return nil
}

// route picks the order a message is about: the order replied to, else the
// one the LLM named, else the only active order the intent fits (items and
// "close" fit open orders, prices and totals fit closed ones).
//
// When it can't tell, it returns the orders it could be (to ask the sender).
func (b *Service) route(m Message, in Interpretation, active []*Order) (*Order, []*Order) {
	if o := b.byReply(m, active); o != nil {
		return o, nil
	}
	fits := map[string]string{IntentOrderList: StatusOpen, IntentOrderChanges: StatusOpen, IntentClose: StatusOpen,
		IntentSetPrices: StatusClosed, IntentSetTotal: StatusClosed}
	if status, ok := fits[in.Intent]; ok {
		var filtered []*Order
		for _, o := range active {
			if o.Status == status {
				filtered = append(filtered, o)
			}
		}
		if len(filtered) > 0 {
			active = filtered
		}
	}
	if ref := norm(in.OrderRef); ref != "" {
		var matches []*Order
		for _, o := range active {
			if norm(o.Restaurant) == ref {
				matches = append(matches, o)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return nil, matches
		}
	}
	if len(active) == 1 {
		return active[0], nil
	}
	return nil, active
}

func (b *Service) context(m Message, active []*Order) Context {
	c := Context{BotUsername: b.username, Message: m.Text}
	if o := b.byReply(m, active); o != nil {
		c.ReplyToOrder = o.Restaurant
	}
	c.KnownRestaurants, _ = b.st.Restaurants()
	for _, o := range active {
		oc := OrderContext{Ref: o.Restaurant, Status: o.Status, Lines: []CombinedLine{}}
		for _, cl := range o.combined() {
			oc.Lines = append(oc.Lines, cl.CombinedLine)
		}
		oc.KnownItems, _ = b.st.Items(o.Restaurant)
		oc.Aliases, _ = b.st.Aliases(o.Restaurant)
		c.Orders = append(c.Orders, oc)
	}
	return c
}

func (b *Service) remember(chatID string, m Member) {
	if b.members[chatID] == nil {
		b.members[chatID] = map[string]Member{}
	}
	b.members[chatID][m.ID] = m
}

// resolver matches written names to accounts: stored "I'm X" links first,
// then the username / display name / first name of members the bot has seen.
func (b *Service) resolver(chatID string) resolver {
	links, _ := b.st.NameLinks(chatID)
	members := b.members[chatID]
	return func(name string) string {
		n := norm(name)
		if id, ok := links[n]; ok {
			return id
		}
		found := ""
		for _, m := range members {
			if nameMatches(n, m) {
				if found != "" && found != m.ID {
					return ""
				}
				found = m.ID
			}
		}
		return found
	}
}

func nameMatches(n string, m Member) bool {
	if n == "" {
		return false
	}
	if m.Username != "" && n == norm(strings.TrimPrefix(m.Username, "@")) {
		return true
	}
	full := norm(m.Name)
	if n == full {
		return true
	}
	f := strings.Fields(full)
	return len(f) > 0 && n == f[0]
}

func (b *Service) save(o *Order) {
	data, err := json.Marshal(o)
	if err != nil {
		b.log.Error("marshal order failed", "order", o.ref(), "impact", "change not saved", "err", err)
		return
	}
	id, err := b.st.SaveOrder(o.ID, o.ChatID, o.CreatedAt, data)
	if err != nil {
		b.log.Error("store: save order failed", "order", o.ref(), "impact", "change lost on restart", "err", err)
		return
	}
	o.ID = id
}

// typing shows "typing…" (if the platform supports it) until the returned func is called.
func (b *Service) typing(ctx context.Context, chatID string) (stop func()) {
	t, ok := b.msg.(Typer)
	if !ok {
		return func() {}
	}
	done := make(chan struct{})
	log := b.log // b.log changes when the next event starts
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			if err := t.Typing(ctx, chatID); err != nil {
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

func (b *Service) react(ctx context.Context, chatID, msgID, emoji string) {
	if err := b.msg.React(ctx, chatID, msgID, emoji); err != nil {
		b.log.Error("react failed", "chat", chatID, "msg", msgID, "emoji", emoji, "impact", "sender got no feedback", "err", err)
	}
}

func (b *Service) send(ctx context.Context, chatID, text string) {
	if _, err := b.msg.SendText(ctx, chatID, text); err != nil {
		b.log.Error("send failed", "chat", chatID, "impact", "reply not delivered", "err", err)
	}
}

func (b *Service) reason(m Message, why string) {
	if len(b.reasons) >= maxReasons {
		clear(b.reasons)
	}
	b.reasons[m.ChatID+"/"+m.MsgID] = why
}

// fail reacts 🤔 and remembers why, for a "?" reply.
// failLoud is fail for problems people must see now: it also posts why.
func (b *Service) failLoud(ctx context.Context, m Message, why string) {
	b.fail(ctx, m, why)
	b.send(ctx, m.ChatID, why)
}

func (b *Service) fail(ctx context.Context, m Message, why string) {
	b.log.Warn("not applied", "why", why)
	b.reason(m, why)
	b.react(ctx, m.ChatID, m.MsgID, ReactHuh)
}

// closesLog is when o closes, for the log.
func closesLog(o *Order, def time.Duration) any {
	if o.ClosesAt.IsZero() {
		return "default (" + def.String() + " after opening)"
	}
	return o.ClosesAt
}

// ref names an order in logs: its restaurant and stored id, e.g. "Costa#3".
func (o *Order) ref() string { return fmt.Sprintf("%s#%d", o.Restaurant, o.ID) }

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}

// scope makes b.log carry attrs (and the event kind) until the returned func
// runs, so every line logged while handling one event can be grouped. It also
// turns a panic into an ERROR line with the stack, so one bad message doesn't
// stop the bot. Call it with the mutex held: defer b.scope(...)().
func (b *Service) scope(event string, attrs ...any) func() {
	b.log = b.base.With(append([]any{"event", event}, attrs...)...)
	return func() {
		if p := recover(); p != nil {
			b.log.Error("panic", "panic", fmt.Sprint(p), "impact", "event dropped", "stack", string(debug.Stack()))
		}
		b.log = b.base
	}
}
