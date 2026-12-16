package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// When a message could belong to more than one order, the bot lists the
// orders and keeps the message aside. Replying to that list with a number (or
// the restaurant's name) applies the original message to that order, without
// asking the LLM again.

const choiceTTL = 2 * time.Hour

// pendingChoice is a message waiting for its sender to pick an order.
type pendingChoice struct {
	msg     Message
	kind    string // what msg is, for the log
	orders  []*Order
	resume  func(ctx context.Context, o *Order) // handles msg for the order picked
	created time.Time
}

// askWhichOrder posts the numbered list of orders m could be for, and keeps
// resume to handle m once its sender picks one.
func (svc *Service) askWhichOrder(ctx context.Context, m Message, kind string, orders []*Order, resume func(context.Context, *Order)) {
	if m.quiet {
		svc.log.Debug("not asking which order, quietly", "kind", kind, "candidates", len(orders))
		return
	}
	p := &pendingChoice{msg: m, kind: kind, orders: orders, resume: resume, created: svc.now()}
	id, err := svc.msg.SendText(ctx, p.msg.ChatID, choiceText(p, svc.loc, ""))
	if err != nil {
		svc.log.Error("send \"which order?\" failed", "impact", "message not applied, sender saw 🤔", "err", err)
		svc.fail(ctx, p.msg, "Which order is this for? Send it as a reply to the order's first message.")
		return
	}
	for k, old := range svc.pending {
		if svc.now().Sub(old.created) > choiceTTL {
			delete(svc.pending, k)
		}
	}
	svc.pending[msgKey(p.msg.ChatID, id)] = p
	svc.log.Info("asked which order", "kind", p.kind, "candidates", len(p.orders), "question_msg", id)
}

func choiceText(p *pendingChoice, loc *time.Location, picked string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s, which order is this for?\n", p.msg.From.Name)
	for i, o := range p.orders {
		fmt.Fprintf(&sb, "%d. %s (%s): %s\n", i+1, o.Restaurant, o.InitiatorName, orderState(o, loc))
	}
	if picked != "" {
		fmt.Fprintf(&sb, "→ %s", picked)
	} else {
		sb.WriteString("Reply to this message with the number.")
	}
	return sb.String()
}

func orderState(o *Order, loc *time.Location) string {
	switch o.Status {
	case StatusOpen:
		return "open, closes " + o.ClosesAt.In(loc).Format("15:04")
	case StatusClosed:
		return "closed, waiting for prices"
	case StatusSplit:
		return "split posted, waiting for payments"
	case StatusDone:
		return "done, only its starter ordered"
	}
	return o.Status
}

// answerChoice handles a reply to a "which order?" question. It returns false
// if m isn't such a reply.
func (svc *Service) answerChoice(ctx context.Context, m Message) bool {
	if m.ReplyToMsgID == "" {
		return false
	}
	key := msgKey(m.ChatID, m.ReplyToMsgID)
	p, ok := svc.pending[key]
	if !ok {
		return false
	}
	if m.From.ID != p.msg.From.ID && !svc.dev {
		svc.log.Debug("\"which order?\" answered by someone else, ignored", "from", m.From.ID)
		return true
	}
	o := pickOrder(strings.TrimSpace(m.Text), p.orders)
	if o == nil {
		svc.fail(ctx, m, fmt.Sprintf("Reply with a number from 1 to %d.", len(p.orders)))
		return true
	}
	if !isActive(o) || !svc.has(o) {
		svc.fail(ctx, m, "That order isn't open any more.")
		return true
	}
	delete(svc.pending, key)
	if err := svc.msg.EditText(ctx, m.ChatID, m.ReplyToMsgID, choiceText(p, svc.loc, fmt.Sprintf("%s (%s)", o.Restaurant, o.InitiatorName))); err != nil {
		svc.log.Error("edit \"which order?\" failed", "impact", "question doesn't show the pick", "err", err)
	}
	svc.log.Info("order chosen", "order", o.ref(), "kind", p.kind, "original_msg", p.msg.MsgID)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	p.resume(ctx, o)
	return true
}

// pickOrder reads "2", "2.", "#2" or a restaurant name.
func pickOrder(s string, orders []*Order) *Order {
	if n, err := strconv.Atoi(strings.Trim(s, "#. ")); err == nil {
		if n >= 1 && n <= len(orders) {
			return orders[n-1]
		}
		return nil
	}
	var match *Order
	for _, o := range orders {
		if norm(o.Restaurant) == norm(s) {
			if match != nil {
				return nil
			}
			match = o
		}
	}
	return match
}

// has says whether o is still kept (not deleted since).
func (svc *Service) has(o *Order) bool { return slices.Contains(svc.orders, o) }
