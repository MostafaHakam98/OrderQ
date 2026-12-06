package api

import (
	"context"
	"fmt"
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
	kind    string // "message", "list" or "photo"
	in      Interpretation
	list    rawList
	orders  []*Order
	created time.Time
}

// askWhichOrder posts the numbered list of candidate orders and remembers m.
func (b *Service) askWhichOrder(ctx context.Context, p *pendingChoice) {
	p.created = b.now()
	id, err := b.msg.SendText(ctx, p.msg.ChatID, choiceText(p, b.loc, ""))
	if err != nil {
		b.log.Error("send \"which order?\" failed", "impact", "message not applied, sender saw 🤔", "err", err)
		b.fail(ctx, p.msg, "Which order is this for? Send it as a reply to the order's first message.")
		return
	}
	for k, old := range b.pending { // forget old questions
		if b.now().Sub(old.created) > choiceTTL {
			delete(b.pending, k)
		}
	}
	b.pending[p.msg.ChatID+"/"+id] = p
	b.log.Info("asked which order", "kind", p.kind, "candidates", len(p.orders), "question_msg", id)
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
		if !o.ClosesAt.IsZero() {
			return "open, closes " + o.ClosesAt.In(loc).Format("15:04")
		}
		return "open"
	case StatusClosed:
		return "closed, waiting for prices"
	case StatusSplit:
		return "split posted, waiting for payments"
	}
	return o.Status
}

// answerChoice handles a reply to a "which order?" question. It returns false
// if m isn't such a reply.
func (b *Service) answerChoice(ctx context.Context, m Message) bool {
	if m.ReplyToMsgID == "" {
		return false
	}
	key := m.ChatID + "/" + m.ReplyToMsgID
	p, ok := b.pending[key]
	if !ok {
		return false
	}
	if m.From.ID != p.msg.From.ID && !b.dev {
		b.log.Debug("\"which order?\" answered by someone else, ignored", "from", m.From.ID)
		return true // only the person who sent the message picks; ignore others
	}
	o := pickOrder(strings.TrimSpace(m.Text), p.orders)
	if o == nil {
		b.fail(ctx, m, fmt.Sprintf("Reply with a number from 1 to %d.", len(p.orders)))
		return true
	}
	if o.Status == StatusCancelled || !b.has(o) {
		b.fail(ctx, m, "That order isn't open any more.")
		return true
	}
	delete(b.pending, key)
	if err := b.msg.EditText(ctx, m.ChatID, m.ReplyToMsgID, choiceText(p, b.loc, fmt.Sprintf("%s (%s)", o.Restaurant, o.InitiatorName))); err != nil {
		b.log.Error("edit \"which order?\" failed", "impact", "question doesn't show the pick", "err", err)
	}
	b.log.Info("order chosen", "order", o.ref(), "kind", p.kind, "original_msg", p.msg.MsgID)
	b.react(ctx, m.ChatID, m.MsgID, ReactOK)
	switch p.kind {
	case "list":
		b.handleList(ctx, p.msg, p.list, o)
	case "photo":
		b.handleImage(ctx, p.msg, o)
	default:
		b.apply(ctx, p.msg, p.in, b.active(p.msg.ChatID), o)
	}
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

func (b *Service) has(o *Order) bool {
	for _, x := range b.orders {
		if x == o {
			return true
		}
	}
	return false
}
