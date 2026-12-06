package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"time"
)

// initiatorOnly intents can only come from whoever started the order.
var initiatorOnly = map[string]bool{IntentClose: true, IntentCancel: true, IntentSetPrices: true,
	IntentSetTotal: true, IntentRename: true, IntentMerge: true}

// apply carries out what the LLM read in m. forced is the order picked in
// answer to "which order?" (or nil).
func (svc *Service) apply(ctx context.Context, m Message, in Interpretation, active []*Order, forced *Order) {
	if in.Intent == IntentNone || in.Intent == "" {
		svc.log.Debug("nothing to do", "intent", in.Intent)
		return
	}
	if in.Intent == IntentOpenOrder && !m.MentionsBot && !m.ReplyToBot {
		// Opening needs a mention, so chatter about food never opens an order.
		svc.fail(ctx, m, fmt.Sprintf("To start an order, mention me (\"@%s order from Lamada\") or send the list (\"Lamada order:\" and the items below it).", svc.username))
		return
	}
	if !in.Confident {
		svc.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
		return
	}

	switch in.Intent {
	case IntentOpenOrder:
		svc.open(ctx, m, in)
		return
	case IntentIdentity:
		svc.linkIdentity(ctx, m, in)
		return
	}

	o := svc.target(ctx, m, in, active, forced)
	if o == nil {
		return
	}
	svc.learnOwnNames(m, writtenNames(in))
	if initiatorOnly[in.Intent] && m.From.ID != o.InitiatorID {
		svc.fail(ctx, m, fmt.Sprintf("Only %s, who started the %s order, can do that.", o.InitiatorName, o.Restaurant))
		return
	}

	switch in.Intent {
	case IntentOrderList:
		svc.mergeOrderList(ctx, m, in, o)
	case IntentOrderChanges:
		svc.changeOrder(ctx, m, in, o)
	case IntentClose:
		svc.closeOrder(ctx, m, o)
	case IntentCancel:
		svc.cancelOrder(ctx, m, o)
	case IntentRename, IntentMerge:
		svc.editLines(ctx, m, in, o)
	case IntentSetPrices, IntentSetTotal:
		svc.setPrices(ctx, m, in, o)
	default:
		svc.log.Error("unhandled intent", "intent", in.Intent, "impact", "sender saw 🤔")
		svc.fail(ctx, m, "I wasn't sure what you meant, so I didn't change anything.")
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
		svc.askWhichOrder(ctx, &pendingChoice{msg: m, kind: "message", in: in, orders: candidates})
	} else {
		svc.log.Debug("no order fits", "intent", in.Intent, "order_ref", in.OrderRef, "active_orders", len(active))
		svc.fail(ctx, m, "There's no open order for that. Start one with a list like \"Costa order:\" or by mentioning me.")
	}
	return nil
}

// writtenNames is every name the sender wrote for items they put in.
func writtenNames(in Interpretation) []NameQty {
	switch in.Intent {
	case IntentOrderList:
		return listNames(in.Lines)
	case IntentOrderChanges:
		var out []NameQty
		for _, op := range in.Ops {
			if op.Op == "add" || op.Op == "set_qty" {
				out = append(out, op.Names...)
			}
		}
		return out
	}
	return nil
}

// linkIdentity stores "I'm X": the name X means the sender in this chat.
func (svc *Service) linkIdentity(ctx context.Context, m Message, in Interpretation) {
	name := clean(in.Identity)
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
	if !svc.isOpen(ctx, m, o) {
		return
	}
	if len(in.Lines) == 0 {
		svc.fail(ctx, m, "I couldn't read any items in that list.")
		return
	}
	reaction := ReactOK
	if o.mergeList(in.Lines, m.From, svc.resolver(o.ChatID)) {
		reaction = ReactLook
		svc.reason(m, keptOthers)
	}
	svc.orderChanged(ctx, m, in, o, reaction)
}

// changeOrder applies add / remove / quantity changes to o, all or none.
func (svc *Service) changeOrder(ctx context.Context, m Message, in Interpretation, o *Order) {
	if !svc.isOpen(ctx, m, o) {
		return
	}
	before, _ := json.Marshal(o.Lines)
	edits := len(o.Edits)
	if len(in.Ops) == 0 || !o.applyOps(in.Ops, m.From, svc.resolver(o.ChatID)) {
		var restored []*Line
		_ = json.Unmarshal(before, &restored)
		o.Lines, o.Edits = restored, o.Edits[:edits]
		svc.log.Debug("ops didn't match the order", "order", o.ref(), "ops", len(in.Ops))
		svc.fail(ctx, m, "I couldn't match that to the order (which item, or whose?).")
		return
	}
	svc.orderChanged(ctx, m, in, o, ReactOK)
}

func (svc *Service) orderChanged(ctx context.Context, m Message, in Interpretation, o *Order, reaction string) {
	svc.save(o)
	svc.log.Info("order changed", "order", o.ref(), "intent", in.Intent, "lines", len(o.Lines), "kept_others", reaction == ReactLook)
	svc.react(ctx, m.ChatID, m.MsgID, reaction)
}

func (svc *Service) closeOrder(ctx context.Context, m Message, o *Order) {
	if !svc.isOpen(ctx, m, o) {
		return
	}
	if len(o.Lines) == 0 {
		svc.fail(ctx, m, fmt.Sprintf("The %s order is empty.", o.Restaurant))
		return
	}
	svc.close(ctx, o, "initiator")
}

func (svc *Service) cancelOrder(ctx context.Context, m Message, o *Order) {
	if o.Status != StatusOpen && o.Status != StatusClosed {
		svc.fail(ctx, m, "That order can't be cancelled any more.")
		return
	}
	o.Status = StatusCancelled
	svc.save(o)
	svc.log.Info("order cancelled", "order", o.ref(), "by", "initiator")
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// editLines renames a line or merges one line into another, before the split.
func (svc *Service) editLines(ctx context.Context, m Message, in Interpretation, o *Order) {
	if o.Status != StatusOpen && o.Status != StatusClosed {
		svc.fail(ctx, m, "The split is already posted.")
		return
	}
	if !svc.renameOrMerge(o, in) {
		svc.fail(ctx, m, "I couldn't find those line numbers.")
		return
	}
	svc.save(o)
	svc.log.Info("order lines edited", "order", o.ref(), "intent", in.Intent)
	svc.refreshSummary(ctx, o)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// setPrices stores typed unit prices and/or the total, and posts the split
// once every line is priced and the total is known.
func (svc *Service) setPrices(ctx context.Context, m Message, in Interpretation, o *Order) {
	if o.Status != StatusClosed && o.Status != StatusSplit {
		svc.fail(ctx, m, fmt.Sprintf("Close the %s order first, then send prices.", o.Restaurant))
		return
	}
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
	missing := missingPrices(o)
	svc.log.Info("prices set", "order", o.ref(), "priced", len(in.Prices), "missing", len(missing), "has_total", o.Total > 0)
	if len(missing) > 0 {
		if in.Total > 0 {
			svc.fail(ctx, m, "Prices are still missing for lines "+joinInts(missing)+".")
		} else {
			svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
		}
		return
	}
	if o.Total <= 0 {
		svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
		return
	}
	o.Notes = nil
	if err := svc.postSplit(ctx, o, true); err != nil {
		svc.log.Warn("split failed", "order", o.ref(), "err", err)
		svc.fail(ctx, m, "I couldn't split it: "+err.Error()+".")
		return
	}
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// isOpen says whether o still takes items; if not, it tells the sender.
func (svc *Service) isOpen(ctx context.Context, m Message, o *Order) bool {
	if o.Status == StatusOpen {
		return true
	}
	svc.fail(ctx, m, fmt.Sprintf("The %s order is already closed.", o.Restaurant))
	return false
}

// keptOthers explains a 👀 on a list that left out other people's lines.
const keptOthers = "I kept lines from other people that your list left out. They can remove their own lines."

func (svc *Service) open(ctx context.Context, m Message, in Interpretation) {
	name := clean(in.Restaurant)
	if name == "" {
		svc.fail(ctx, m, "Which restaurant?")
		return
	}
	o := svc.newOrder(m, svc.canonicalRestaurant(name))
	if in.CloseInMinutes > 0 {
		o.ClosesAt = o.CreatedAt.Add(time.Duration(in.CloseInMinutes) * time.Minute)
	} else if c := cutoffRe.FindStringSubmatch("by " + in.Cutoff); c != nil {
		var h, mi int
		fmt.Sscan(c[1], &h)
		fmt.Sscan(c[2], &mi)
		o.ClosesAt = cutoffTime(svc.now(), svc.loc, h, mi)
	} else if in.Cutoff != "" {
		svc.log.Warn("cutoff not understood, using the default", "cutoff", in.Cutoff, "default", svc.defaultCutoff)
	}
	svc.save(o)
	svc.log.Info("order opened", "order", o.ref(), "via", "mention", "closes", closesLog(o, svc.defaultCutoff))
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// newOrder opens an order; the sender of m is the initiator.
func (svc *Service) newOrder(m Message, restaurant string) *Order {
	o := &Order{ChatID: m.ChatID, Restaurant: restaurant, InitiatorID: m.From.ID, InitiatorName: m.From.Name,
		StartMsgID: m.MsgID, Status: StatusOpen, CreatedAt: svc.now()}
	svc.orders = append(svc.orders, o)
	return o
}

// close closes o and posts its summary. by is who closed it, for the log.
func (svc *Service) close(ctx context.Context, o *Order, by string) {
	o.Status = StatusClosed
	o.ClosedAt = svc.now()
	id, err := svc.msg.SendText(ctx, o.ChatID, summaryText(o, svc.resolver(o.ChatID)))
	if err != nil {
		svc.log.Error("send summary failed", "order", o.ref(), "impact", "order closed but nobody was shown the summary", "err", err)
	}
	o.SummaryMsgID = id
	svc.save(o)
	svc.log.Info("order closed", "order", o.ref(), "by", by, "lines", len(o.Lines), "summary_msg", id)
}

func (svc *Service) refreshSummary(ctx context.Context, o *Order) {
	if o.SummaryMsgID == "" {
		return
	}
	if err := svc.msg.EditText(ctx, o.ChatID, o.SummaryMsgID, summaryText(o, svc.resolver(o.ChatID))); err != nil {
		svc.log.Error("edit summary failed", "order", o.ref(), "impact", "summary shows old lines", "err", err)
	}
}

func (svc *Service) renameOrMerge(o *Order, in Interpretation) bool {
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
