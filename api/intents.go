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
	// routeTo is the status of the orders a message with this intent goes
	// to when it doesn't say which order ("" = any active order).
	routeTo string
	// allowed says whether the intent can act on o now; refusal says why not.
	allowed func(o *Order) bool
	refusal func(o *Order) string
	run     func(svc *Service, ctx context.Context, m Message, in Interpretation, o *Order)
}

var intentRules = map[string]intentRule{
	IntentOrderList:    {routeTo: StatusOpen, allowed: isOpen, refusal: alreadyClosed, run: (*Service).mergeOrderList},
	IntentOrderChanges: {routeTo: StatusOpen, allowed: isOpen, refusal: alreadyClosed, run: (*Service).changeOrder},
	IntentClose:        {initiatorOnly: true, routeTo: StatusOpen, allowed: isOpen, refusal: alreadyClosed, run: (*Service).closeOrder},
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
	case in.Intent == IntentOpenOrder && !m.MentionsBot && !m.ReplyToBot:
		// Opening needs a mention, so chatter about food never opens an order.
		svc.fail(ctx, m, fmt.Sprintf("To start an order, mention me (\"@%s order from Lamada\") or send the list (\"Lamada order:\" and the items below it).", svc.username))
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
	case !rule.allowed(o):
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
	svc.mergeLines(ctx, m, o, in.Lines, len(in.Lines))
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
	svc.save(o)
	svc.log.Info("order changed", "order", o.ref(), "ops", len(in.Ops), "lines", len(o.Lines))
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

func (svc *Service) closeOrder(ctx context.Context, m Message, _ Interpretation, o *Order) {
	if len(o.Lines) == 0 {
		svc.fail(ctx, m, fmt.Sprintf("The %s order is empty.", o.Restaurant))
		return
	}
	svc.close(ctx, o, "initiator")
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
	o := svc.newOrder(m, svc.canonicalRestaurant(name))
	if in.CloseInMinutes > 0 {
		o.ClosesAt = o.CreatedAt.Add(time.Duration(in.CloseInMinutes) * time.Minute)
	} else if h, mi, ok := parseClock(in.Cutoff); ok {
		o.ClosesAt = cutoffTime(o.CreatedAt, svc.loc, h, mi)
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
func (svc *Service) close(ctx context.Context, o *Order, by string) {
	o.Status = StatusClosed
	o.ClosedAt = svc.now()
	svc.showSummary(ctx, o)
	svc.save(o)
	svc.log.Info("order closed", "order", o.ref(), "by", by, "lines", len(o.Lines), "summary_msg", o.SummaryMsgID)
}

// showSummary posts o's summary once it is closed, or updates the one posted.
func (svc *Service) showSummary(ctx context.Context, o *Order) {
	if o.Status == StatusOpen {
		return
	}
	text := summaryText(o, svc.resolver(o.ChatID))
	if o.SummaryMsgID != "" {
		if err := svc.msg.EditText(ctx, o.ChatID, o.SummaryMsgID, text); err != nil {
			svc.log.Error("edit summary failed", "order", o.ref(), "impact", "summary shows old lines", "err", err)
		}
		return
	}
	id, err := svc.msg.SendText(ctx, o.ChatID, text)
	if err != nil {
		svc.log.Error("send summary failed", "order", o.ref(), "impact", "order closed but nobody was shown the summary", "err", err)
	}
	o.SummaryMsgID = id
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}
