package api

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// askRemindEvery is how often whoever is owed on an order can have its
// payment reminder posted by sending the bot "remind" privately.
const askRemindEvery = time.Hour

// handleAskRemind answers a private "remind": for each order the sender is
// owed on (they started it and someone still owes), it posts the order's
// payment reminder in its group, at most once every askRemindEvery, without
// moving the scheduled reminders. The sender is told privately what was done.
// It reports whether m was such a request.
func (svc *Service) handleAskRemind(ctx context.Context, m Message) bool {
	if phraseKey(m.Text) != "remind" {
		return false
	}
	now := svc.now()
	var replies []string
	for _, o := range svc.orders {
		if !owes(o) || o.InitiatorID == "" || (o.InitiatorID != m.From.ID && o.InitiatorID != m.FromAlt) {
			continue
		}
		if next := o.AskedRemindAt.Add(askRemindEvery); now.Before(next) {
			svc.log.Info("asked reminder too soon", "order", o.ref(), "next_at", next)
			replies = append(replies, fmt.Sprintf("The %s order was reminded at %s. You can remind again at %s.",
				o.Restaurant, o.AskedRemindAt.In(svc.loc).Format("15:04"), next.In(svc.loc).Format("15:04")))
			continue
		}
		svc.orient(ctx, o.ChatID)
		svc.linkShares(ctx, o.ChatID, []*Order{o})
		if !svc.remindOrder(ctx, o, svc.payLinks(o.ChatID)[o.InitiatorID]) {
			replies = append(replies, fmt.Sprintf("I couldn't post the reminder for the %s order. Try again in a bit.", o.Restaurant))
			continue
		}
		o.AskedRemindAt = now
		svc.save(o)
		svc.log.Info("asked reminder sent", "order", o.ref(), "chat", o.ChatID, "unpaid", unpaid(o))
		replies = append(replies, fmt.Sprintf("📣 Reminded the group about the %s order: %d still owe.", o.Restaurant, unpaid(o)))
	}
	if len(replies) == 0 {
		svc.log.Info("asked reminder: nothing owed to the sender")
		replies = append(replies, "Nobody owes you on an order right now, so there's nothing to remind about.")
	}
	svc.send(ctx, m.ChatID, strings.Join(replies, "\n"))
	return true
}
