package api

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// An intentRule says who may carry out an intent that acts on an order, on
// which orders, and what it does.
type intentRule struct {
	initiatorOnly bool
	// lateEdit: also allowed on a closed order that takesEdits.
	lateEdit bool
	// routeTo is the status of the orders a message with this intent goes
	// to when it doesn't say which order ("" = any active order).
	routeTo string
	// allowed says whether the intent can act on o now; refusal says why not.
	allowed func(o *Order) bool
	refusal func(o *Order) string
	run     func(svc *Service, ctx context.Context, m Message, in Interpretation, o *Order)
}

var intentRules = map[string]intentRule{
	IntentOrderList:    {routeTo: StatusOpen, lateEdit: true, allowed: isOpen, refusal: alreadyClosed, run: (*Service).mergeOrderList},
	IntentOrderChanges: {routeTo: StatusOpen, lateEdit: true, allowed: isOpen, refusal: alreadyClosed, run: (*Service).changeOrder},
	IntentClose:        {initiatorOnly: true, routeTo: StatusOpen, allowed: isOpen, refusal: alreadyClosed, run: (*Service).closeOrder},
	IntentSetCutoff:    {routeTo: StatusOpen, allowed: isOpen, refusal: alreadyClosed, run: (*Service).setCutoff},
	IntentCancel: {initiatorOnly: true, allowed: isActive, run: (*Service).cancelOrder,
		refusal: func(*Order) string { return "That order can't be cancelled any more." }},
	IntentRename:    {initiatorOnly: true, allowed: isActive, refusal: splitPosted, run: (*Service).renameLine},
	IntentMerge:     {initiatorOnly: true, allowed: isActive, refusal: splitPosted, run: (*Service).mergeLine},
	IntentSetPrices: priceRule,
	IntentSetTotal:  priceRule,
}

var (
	priceRule = intentRule{initiatorOnly: true, routeTo: StatusClosed, run: (*Service).setPrices,
		allowed: func(o *Order) bool { return o.Status == StatusClosed },
		refusal: func(o *Order) string { return fmt.Sprintf("Close the %s order first, then send prices.", o.Restaurant) }}
)

func isOpen(o *Order) bool { return o.Status == StatusOpen }

// stale says o closed over an hour ago and still waits for prices: a list or
// change now is for another order the bot didn't see, not a late one.
func stale(o *Order, now time.Time) bool {
	return o.Status == StatusClosed && now.Sub(o.ClosedAt) > time.Hour
}

// lateEdits is how long after an order closes others can still fix their
// lines: "Ha order now" often comes just before the final list, and someone
// says "Wait" right after.
const lateEdits = 10 * time.Minute

// takesEdits says whether m's sender can still change o's lines: while it is
// open, and once closed until it is priced, its initiator (who posts the
// final list) until it is stale, and others for lateEdits. While a receipt
// doesn't match, anyone replying about the order can fix it.
func (svc *Service) takesEdits(o *Order, m Message) bool {
	if isOpen(o) {
		return true
	}
	if o.Status != StatusClosed || len(o.Prices) > 0 || o.Total > 0 {
		return false
	}
	if o.Receipt != nil && byReply(m, []*Order{o}) != nil {
		return true // fixing the order to match its receipt
	}
	if stale(o, svc.now()) {
		return false
	}
	return m.From.ID == o.InitiatorID || svc.now().Sub(o.ClosedAt) < lateEdits
}

func alreadyClosed(o *Order) string {
	return fmt.Sprintf("The %s order is already closed.", o.Restaurant)
}

func splitPosted(*Order) string { return "The split is already posted." }

// apply carries out what the LLM read in m. forced is the order picked in
// answer to "which order?" (or nil).
func (svc *Service) apply(ctx context.Context, m Message, in Interpretation, active []*Order, forced *Order) {
	switch {
	case in.Intent == IntentNone || in.Intent == "":
		svc.log.Debug("nothing to do", "intent", in.Intent)
		return
	case in.Intent == IntentOpenOrder && !m.MentionsBot && !m.ReplyToBot && !svc.readAll:
		// Opening needs a mention or a header, so "Had 3ayz costa?" never
		// opens an order; it's an invitation to people, so no 🤔 either.
		// (Reading every message, the model can tell an invitation from chatter.)
		svc.log.Debug("open without a mention, ignored", "restaurant", in.Restaurant)
		return
	case !in.Confident:
		svc.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
		return
	case in.Intent == IntentOpenOrder:
		svc.open(ctx, m, in)
		return
	case in.Intent == IntentIdentity:
		svc.linkIdentity(ctx, m, in)
		return
	}
	rule, ok := intentRules[in.Intent]
	if !ok {
		svc.log.Error("unhandled intent", "intent", in.Intent, "impact", "sender saw 🤔")
		svc.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
		return
	}
	o := svc.target(ctx, m, in, active, forced)
	switch {
	case o == nil:
	case rule.initiatorOnly && m.From.ID != o.InitiatorID:
		svc.fail(ctx, m, fmt.Sprintf("Only %s, who started the %s order, can do that.", o.InitiatorName, o.Restaurant))
	case !rule.allowed(o) && !(rule.lateEdit && svc.takesEdits(o, m)):
		if stale(o, svc.now()) && byReply(m, []*Order{o}) == nil && !m.MentionsBot && !m.ReplyToBot {
			// Closed long ago and not named: the message is about something else.
			svc.log.Debug("not for an order closed long ago, ignored", "order", o.ref(), "intent", in.Intent)
			return
		}
		svc.fail(ctx, m, rule.refusal(o))
	default:
		rule.run(svc, ctx, m, in, o)
	}
}

// target is the order m is about: forced, else the routed one. When none
// fits it asks which order (or says there is none) and returns nil.
func (svc *Service) target(ctx context.Context, m Message, in Interpretation, active []*Order, forced *Order) *Order {
	if forced != nil {
		return forced
	}
	o, candidates := svc.route(m, in, active)
	if o != nil {
		return o
	}
	if len(candidates) > 1 {
		svc.askWhichOrder(ctx, m, "message", candidates, func(ctx context.Context, o *Order) {
			svc.apply(ctx, m, in, svc.active(m.ChatID), o)
		})
	} else {
		svc.log.Debug("no order fits", "intent", in.Intent, "order_ref", in.OrderRef, "active_orders", len(active))
		svc.fail(ctx, m, "There's no open order for that. Start one with a list like \"Costa order:\" or by mentioning me.")
	}
	return nil
}

// linkIdentity stores "I'm X": the name X means the sender in this chat.
func (svc *Service) linkIdentity(ctx context.Context, m Message, in Interpretation) {
	name := norm(in.Identity)
	if name == "" {
		svc.fail(ctx, m, "I didn't catch the name.")
		return
	}
	if err := svc.st.LinkName(m.ChatID, name, m.From.ID); err != nil {
		svc.log.Error("store: link name failed", "impact", "identity not saved", "err", err)
		svc.fail(ctx, m, "I couldn't save that.")
		return
	}
	svc.log.Info("identity linked")
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// mergeOrderList merges a list the LLM read into o.
func (svc *Service) mergeOrderList(ctx context.Context, m Message, in Interpretation, o *Order) {
	if len(in.Lines) == 0 {
		svc.fail(ctx, m, "I couldn't read any items in that list.")
		return
	}
	repost := isRepost(o, in.Lines)
	svc.mergeLines(ctx, m, o, in.Lines, len(in.Lines), repost)
	kind := listTip(strings.Split(m.Text, "\n"))
	if kind == "" && repost && byReply(m, []*Order{o}) == nil {
		kind = tipHeader
	}
	svc.tip(ctx, m, kind, o.Restaurant)
}

// isRepost says whether lines the model read without a header are the whole
// order reposted (it repeats at least half of o's items, and at least two),
// rather than someone sending just their own items ("2x 3 strips spicy"),
// which must not remove anything.
func isRepost(o *Order, lines []ItemLine) bool {
	have := o.combined()
	items := map[string]bool{}
	for _, c := range have {
		items[c.key] = true
	}
	repeated := map[string]bool{}
	for _, l := range lines {
		if k := norm(l.Item); items[k] {
			repeated[k] = true
		}
	}
	return len(repeated) >= 2 && 2*len(repeated) >= len(have)
}

// changeOrder applies add / remove / quantity changes to o, all or none.
func (svc *Service) changeOrder(ctx context.Context, m Message, in Interpretation, o *Order) {
	if len(in.Ops) == 0 || !o.applyOps(in.Ops, m.From, svc.resolver(o.ChatID)) {
		svc.log.Debug("ops didn't match the order", "order", o.ref(), "ops", len(in.Ops))
		svc.fail(ctx, m, "I couldn't match that to the order (which item, or whose?).")
		return
	}
	var written []NameQty
	for _, op := range in.Ops {
		if op.Op == OpAdd || op.Op == OpSetQty {
			written = append(written, op.Names...)
		}
	}
	svc.learnOwnNames(m, written)
	o.MsgIDs = append(o.MsgIDs, m.MsgID)
	svc.showOrder(ctx, o)
	svc.save(o)
	svc.log.Info("order changed", "order", o.ref(), "ops", len(in.Ops), "lines", len(o.Lines))
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	svc.recheckReceipt(ctx, o)
}

func (svc *Service) closeOrder(ctx context.Context, m Message, _ Interpretation, o *Order) {
	if len(o.Lines) == 0 {
		svc.fail(ctx, m, fmt.Sprintf("The %s order is empty.", o.Restaurant))
		return
	}
	svc.close(ctx, o, "initiator")
}

// setCutoff moves o's cutoff to the time the model read ("cutoff 2pm",
// "5 more minutes").
func (svc *Service) setCutoff(ctx context.Context, m Message, in Interpretation, o *Order) {
	var at time.Time
	if in.CloseInMinutes > 0 {
		at = svc.now().Add(time.Duration(in.CloseInMinutes) * time.Minute)
	} else if w, t := parseWhen(in.Cutoff, svc.now(), svc.loc); w.OK {
		at = t
	}
	if at.IsZero() {
		svc.fail(ctx, m, "I didn't catch the time.")
		return
	}
	o.ClosesAt = at
	svc.save(o)
	svc.log.Info("cutoff set", "order", o.ref(), "closes", at, "via", "llm")
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

func (svc *Service) cancelOrder(ctx context.Context, m Message, _ Interpretation, o *Order) {
	o.Status = StatusCancelled
	svc.save(o)
	svc.log.Info("order cancelled", "order", o.ref(), "by", "initiator")
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

func (svc *Service) renameLine(ctx context.Context, m Message, in Interpretation, o *Order) {
	svc.linesEdited(ctx, m, o, "renamed", o.rename(in.RenameLine, in.RenameTo))
}

func (svc *Service) mergeLine(ctx context.Context, m Message, in Interpretation, o *Order) {
	svc.linesEdited(ctx, m, o, "merged", o.merge(in.MergeFrom, in.MergeInto))
}

// linesEdited reports a rename or merge of o's lines (ok is whether the line
// numbers existed) and shows it in the summary.
func (svc *Service) linesEdited(ctx context.Context, m Message, o *Order, how string, ok bool) {
	if !ok {
		svc.fail(ctx, m, "I couldn't find those line numbers.")
		return
	}
	svc.save(o)
	svc.log.Info("order lines "+how, "order", o.ref())
	svc.showSummary(ctx, o)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	svc.recheckReceipt(ctx, o)
}

// setPrices stores typed unit prices and/or the total, and posts the split
// once every line is priced and the total is known. A split from typed
// prices teaches the order's item names.
func (svc *Service) setPrices(ctx context.Context, m Message, in Interpretation, o *Order) {
	lines := o.combined()
	for _, p := range in.Prices {
		if p.Line < 1 || p.Line > len(lines) || p.UnitPrice < 0 {
			svc.fail(ctx, m, fmt.Sprintf("There is no line %d.", p.Line))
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
	svc.save(o)
	missing := o.missingPrices()
	svc.log.Info("prices set", "order", o.ref(), "priced", len(in.Prices), "missing", len(missing), "has_total", o.Total > 0)
	switch {
	case len(missing) > 0 && in.Total > 0:
		svc.fail(ctx, m, "Prices are still missing for lines "+joinInts(missing)+".")
		return
	case len(missing) > 0 || o.Total <= 0:
		svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
		return
	}
	o.Notes = nil
	if err := svc.postSplit(ctx, o); err != nil {
		svc.log.Warn("split failed", "order", o.ref(), "err", err)
		svc.fail(ctx, m, "I couldn't split it: "+err.Error()+".")
		return
	}
	svc.learnFromPrices(o)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

func (svc *Service) open(ctx context.Context, m Message, in Interpretation) {
	name := clean(in.Restaurant)
	if name == "" {
		svc.fail(ctx, m, "Which restaurant?")
		return
	}
	name = svc.canonicalRestaurant(name)
	// A second invitation to the same place is chatter; asking the bot
	// for a second order on purpose (two people ordering) is allowed.
	for _, o := range svc.ordersIn(m.ChatID, isOpen) {
		if m.quiet && norm(o.Restaurant) == norm(name) {
			svc.fail(ctx, m, fmt.Sprintf("A %s order is already open.", o.Restaurant))
			return
		}
	}
	o := svc.newOrder(m, name)
	if in.CloseInMinutes > 0 {
		o.ClosesAt = o.CreatedAt.Add(time.Duration(in.CloseInMinutes) * time.Minute)
	} else if w, at := parseWhen(in.Cutoff, o.CreatedAt, svc.loc); w.OK {
		o.ClosesAt = at
	} else if in.Cutoff != "" {
		svc.log.Warn("cutoff not understood, using the default", "cutoff", in.Cutoff, "default", svc.defaultCutoff)
	}
	svc.save(o)
	svc.log.Info("order opened", "order", o.ref(), "via", "mention", "closes", o.ClosesAt)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// newOrder opens an order, closing after the default cutoff; the sender of m
// is the initiator.
func (svc *Service) newOrder(m Message, restaurant string) *Order {
	now := svc.now()
	o := &Order{ChatID: m.ChatID, Restaurant: restaurant, InitiatorID: m.From.ID, InitiatorName: m.From.Name,
		StartMsgID: m.MsgID, Status: StatusOpen, CreatedAt: now, ClosesAt: now.Add(svc.defaultCutoff)}
	svc.orders = append(svc.orders, o)
	return o
}

// close closes o and posts its summary. by is who closed it, for the log.
// An order only its initiator is in is done: nobody owes them, so there is
// no receipt to wait for and no split, and its list goes to them privately.
func (svc *Service) close(ctx context.Context, o *Order, by string) {
	o.Status = StatusClosed
	if onlyInitiator(o, svc.resolver(o.ChatID)) {
		o.Status = StatusDone
	}
	o.ClosedAt = svc.now()
	if o.Status == StatusDone {
		svc.sendDone(ctx, o)
	} else {
		svc.showSummary(ctx, o)
	}
	svc.save(o)
	svc.log.Info("order closed", "order", o.ref(), "by", by, "status", o.Status, "lines", len(o.Lines), "summary_msg", o.SummaryMsgID)
}

// sendDone sends the initiator of a done order its list privately.
func (svc *Service) sendDone(ctx context.Context, o *Order) {
	if o.InitiatorID == "" || isDevAccount(o.InitiatorID) {
		return
	}
	if _, err := svc.msg.SendText(ctx, o.InitiatorID, doneText(o)); err != nil {
		// Telegram bots can only write to people who started them.
		svc.log.Warn("done order list not delivered", "order", o.ref(), "impact", "initiator not sent their list", "err", err)
	}
}

// onlyInitiator says whether every line of o is its initiator's.
func onlyInitiator(o *Order, resolve resolver) bool {
	for _, l := range o.Lines {
		if len(l.Names) == 0 && l.OwnerID != o.InitiatorID {
			return false
		}
		for _, n := range l.Names {
			if resolve(n.Name) != o.InitiatorID {
				return false
			}
		}
	}
	return true
}

// showOrder shows o's lines after a change: the running list while it is
// open, the summary once closed.
func (svc *Service) showOrder(ctx context.Context, o *Order) {
	if isOpen(o) {
		svc.showList(ctx, o, false)
		return
	}
	svc.showSummary(ctx, o)
}

// editWindow is how long after posting the bot edits its own message:
// WhatsApp only lets a message be edited for 15 minutes, and an edit sent
// later doesn't change it.
const editWindow = 14 * time.Minute

// editable says whether a message posted at at can still be edited.
func (svc *Service) editable(at time.Time) bool {
	return svc.now().Sub(at) < editWindow
}

// showList updates o's running list, or posts it if there is none, it can't
// be edited any more, or fresh is set.
func (svc *Service) showList(ctx context.Context, o *Order, fresh bool) {
	if len(o.Lines) == 0 {
		return
	}
	text := listText(o, svc.loc)
	if !fresh && o.ListMsgID != "" && svc.editable(o.ListAt) {
		err := svc.msg.EditText(ctx, o.ChatID, o.ListMsgID, text)
		if err == nil {
			return
		}
		svc.log.Warn("edit list failed, posting it again", "order", o.ref(), "err", err)
	}
	id, err := svc.msg.SendText(ctx, o.ChatID, text)
	if err != nil {
		svc.log.Error("send list failed", "order", o.ref(), "impact", "people don't see the latest list", "err", err)
		return
	}
	if o.ListMsgID != "" {
		o.MsgIDs = append(o.MsgIDs, o.ListMsgID) // replies to an older list still count
	}
	o.ListMsgID, o.ListAt = id, svc.now()
}

// showSummary posts o's summary once it is closed, or updates the one posted
// while it can still be edited.
func (svc *Service) showSummary(ctx context.Context, o *Order) {
	if o.Status == StatusOpen || o.Status == StatusDone {
		return
	}
	text := summaryText(o, svc.resolver(o.ChatID))
	if o.SummaryMsgID != "" {
		if !svc.editable(o.SummaryAt) {
			svc.log.Info("summary too old to edit", "order", o.ref())
			return
		}
		if err := svc.msg.EditText(ctx, o.ChatID, o.SummaryMsgID, text); err != nil {
			svc.log.Error("edit summary failed", "order", o.ref(), "impact", "summary shows old lines", "err", err)
		}
		return
	}
	id, err := svc.msg.SendText(ctx, o.ChatID, text)
	if err != nil {
		svc.log.Error("send summary failed", "order", o.ref(), "impact", "order closed but nobody was shown the summary", "err", err)
	}
	o.SummaryMsgID, o.SummaryAt = id, svc.now()
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}
