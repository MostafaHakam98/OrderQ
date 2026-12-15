package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// askRemindEvery is how often a group's payment reminders can be posted by
// a member sending the bot "remind" privately.
const askRemindEvery = time.Hour

// handleAskRemind answers a private "remind": in each group the sender is a
// member of where someone still owes on an order, it posts the payment
// reminders of all those orders, at most once every askRemindEvery per group,
// without moving the scheduled reminders. The sender is told privately what
// was done. It reports whether m was such a request.
func (svc *Service) handleAskRemind(ctx context.Context, m Message) bool {
	if phraseKey(m.Text) != "remind" {
		return false
	}
	var chats []string
	for _, o := range svc.orders {
		if owes(o) && !slices.Contains(chats, o.ChatID) {
			chats = append(chats, o.ChatID)
		}
	}
	var replies []string
	for _, chatID := range chats {
		if svc.inChat(ctx, chatID, m.From.ID) || (m.FromAlt != "" && svc.inChat(ctx, chatID, m.FromAlt)) {
			replies = append(replies, svc.askRemindChat(ctx, chatID))
		}
	}
	if len(replies) == 0 {
		svc.log.Info("asked reminder: nobody owes in the sender's groups")
		replies = append(replies, "Nobody owes anything in your groups right now, so there's nothing to remind about.")
	}
	svc.send(ctx, m.ChatID, strings.Join(replies, "\n"))
	return true
}

// inChat says whether account id is a member of a chat: on its member list,
// seen there, or in an order there someone still owes on (the bot forgets
// who it saw when it restarts, and not every platform lists members).
func (svc *Service) inChat(ctx context.Context, chatID, id string) bool {
	svc.orient(ctx, chatID)
	if _, ok := svc.members[chatID][id]; ok {
		return true
	}
	for _, o := range svc.ordersIn(chatID, owes) {
		if o.InitiatorID == id || slices.ContainsFunc(o.Shares, func(s *Share) bool { return s.AccountID == id }) {
			return true
		}
	}
	return false
}

// askRemindChat posts the payment reminders of every order someone still owes
// on in a chat, unless they were asked for within askRemindEvery, and says
// what it did.
func (svc *Service) askRemindChat(ctx context.Context, chatID string) string {
	now := svc.now()
	owing := svc.ordersIn(chatID, owes)
	var last time.Time
	for _, o := range owing {
		if o.AskedRemindAt.After(last) {
			last = o.AskedRemindAt
		}
	}
	if next := last.Add(askRemindEvery); now.Before(next) {
		svc.log.Info("asked reminder too soon", "chat", chatID, "next_at", next)
		return fmt.Sprintf("The group was reminded at %s. You can remind again at %s.",
			last.In(svc.loc).Format("15:04"), next.In(svc.loc).Format("15:04"))
	}
	svc.orient(ctx, chatID)
	svc.linkShares(ctx, chatID, owing)
	links := svc.payLinks(chatID)
	var done, failed []string
	for _, o := range owing {
		if !svc.remindOrder(ctx, o, links[o.InitiatorID]) {
			failed = append(failed, o.Restaurant)
			continue
		}
		o.AskedRemindAt = now
		svc.save(o)
		done = append(done, fmt.Sprintf("%s (%d still owe)", o.Restaurant, unpaid(o)))
	}
	svc.log.Info("asked reminder sent", "chat", chatID, "orders", len(done), "failed", len(failed))
	var out []string
	if len(done) > 0 {
		out = append(out, "📣 Reminded the group: "+strings.Join(done, ", ")+".")
	}
	if len(failed) > 0 {
		out = append(out, "I couldn't post the reminder for "+strings.Join(failed, ", ")+". Try again in a bit.")
	}
	return strings.Join(out, "\n")
}
