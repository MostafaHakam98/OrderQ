package api

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Orders never split are deleted retention after opening; settled ones
// settledFor after settling (see docs/data-retention.md).
const (
	retention  = 7 * 24 * time.Hour
	settledFor = 2 * 24 * time.Hour
)

// Tick runs the timed jobs: auto-close, the payment and Instapay reminders,
// receipt reminders, and deleting settled or expired orders.
// Call it every few seconds.
func (svc *Service) Tick(ctx context.Context) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("tick")()
	now := svc.now()

	for _, o := range svc.orders {
		if o.Status != StatusOpen || now.Before(o.ClosesAt.Add(closeGrace)) {
			continue
		}
		if len(o.Lines) == 0 {
			o.Status = StatusCancelled
			svc.save(o)
			svc.log.Info("order cancelled", "order", o.ref(), "by", "cutoff", "reason", "empty at cutoff", "chat", o.ChatID)
			continue
		}
		svc.close(ctx, o, "cutoff")
	}

	if svc.nextReminder.IsZero() {
		// After a restart, not again in the window already reminded in.
		after := now
		if end := svc.reminderWindowEnd(svc.lastReminder); end.After(after) {
			after = end
		}
		svc.nextReminder = svc.pickReminder(after)
		svc.log.Info("next payment reminder", "at", svc.nextReminder)
	}
	if !now.Before(svc.nextReminder) {
		svc.remind(ctx)
		svc.lastReminder = now
		if err := svc.st.SetLastReminder(now); err != nil {
			svc.log.Error("store: save last reminder failed", "impact", "a restart in this window may remind again", "err", err)
		}
		svc.nextReminder = svc.pickReminder(svc.reminderWindowEnd(now)) // once per window
		svc.log.Info("next payment reminder", "at", svc.nextReminder)
	}

	for _, o := range svc.orders {
		if waitsForReceipt(o) && o.ReceiptRemindedAt.IsZero() && !now.Before(o.ClosedAt.Add(receiptWait)) {
			svc.remindReceipt(ctx, o)
		}
	}

	kept := svc.orders[:0]
	for _, o := range svc.orders {
		// Start (or, after an undone payment, stop) the settled clock.
		if s := settled(o); s == o.SettledAt.IsZero() {
			if s {
				o.SettledAt = now
				svc.log.Info("order settled", "order", o.ref(), "status", o.Status, "delete_at", now.Add(settledFor))
			} else {
				o.SettledAt = time.Time{}
				svc.log.Info("order unsettled", "order", o.ref(), "reason", "a payment was undone")
			}
			svc.save(o)
		}
		if expired(o, now) {
			if err := svc.st.DeleteOrder(o.ID); err != nil {
				svc.log.Error("store: delete order failed", "order", o.ref(), "impact", "kept past retention, will retry", "err", err)
				kept = append(kept, o)
				continue
			}
			svc.log.Info("order deleted", "order", o.ref(), "status", o.Status, "reason", "retention")
			continue
		}
		kept = append(kept, o)
	}
	svc.orders = kept
}

// expired orders are deleted: settled ones settledFor after settling, open
// and closed ones that never got split retention after opening.
func expired(o *Order, now time.Time) bool {
	switch {
	case !o.SettledAt.IsZero():
		return now.Sub(o.SettledAt) >= settledFor
	case isActive(o):
		return now.Sub(o.CreatedAt) >= retention
	}
	return false
}

// settled orders are done with: cancelled, done (only the initiator was in
// it), or split and everyone has paid. They are deleted settledFor after
// settling (see docs/data-retention.md).
func settled(o *Order) bool {
	return o.Status == StatusCancelled || o.Status == StatusDone || (isSplit(o) && unpaid(o) == 0)
}

// owes says whether someone still owes money on o.
func owes(o *Order) bool { return isSplit(o) && unpaid(o) > 0 }

// Payment reminders go out once a day, at a random time in each of these
// windows: [start, end) hours, bot location.
var reminderWindows = [][2]int{{10, 22}}

// pickReminder picks a random time after after in the first reminder window
// (bot location) not over yet: in what is left of it when after is inside.
func (svc *Service) pickReminder(after time.Time) time.Time {
	day := after.In(svc.loc)
	for i := 0; ; i++ {
		d := day.AddDate(0, 0, i)
		for _, w := range reminderWindows {
			start := time.Date(d.Year(), d.Month(), d.Day(), w[0], 0, 0, 0, svc.loc)
			end := time.Date(d.Year(), d.Month(), d.Day(), w[1], 0, 0, 0, svc.loc)
			if start.Before(after) {
				start = after
			}
			if left := end.Sub(start); left > time.Second {
				return start.Add(time.Second + time.Duration(svc.rnd.Int64N(int64(left-time.Second))))
			}
		}
	}
}

// reminderWindowEnd is the end of the reminder window t is in, or t when it
// is in none.
func (svc *Service) reminderWindowEnd(t time.Time) time.Time {
	l := t.In(svc.loc)
	for _, w := range reminderWindows {
		start := time.Date(l.Year(), l.Month(), l.Day(), w[0], 0, 0, 0, svc.loc)
		end := time.Date(l.Year(), l.Month(), l.Day(), w[1], 0, 0, 0, svc.loc)
		if !l.Before(start) && l.Before(end) {
			return end
		}
	}
	return t
}

// remind sends every chat its payment reminders and, right after them, its
// Instapay reminders, and reminds again the initiators of closed orders still
// without a receipt.
func (svc *Service) remind(ctx context.Context) {
	now := svc.now()
	due := func(o *Order) bool { return owes(o) && svc.beforeToday(o.CreatedAt, now) }
	var chats []string
	for _, o := range svc.orders {
		if due(o) && !slices.Contains(chats, o.ChatID) {
			chats = append(chats, o.ChatID)
		}
	}
	for _, r := range svc.requests {
		if !slices.Contains(chats, r.ChatID) {
			chats = append(chats, r.ChatID)
		}
	}
	for _, chatID := range chats {
		svc.remindOrders(ctx, chatID, due)
		svc.remindRequests(ctx, chatID, now)
	}
	for _, o := range svc.orders {
		if waitsForReceipt(o) && !o.ReceiptRemindedAt.IsZero() && !now.Before(o.ReceiptRemindedAt.Add(receiptAgain)) {
			svc.remindReceipt(ctx, o)
		}
	}
}

// The initiator of a closed order is reminded privately to send its receipt
// receiptWait after closing, then with the payment reminder, at most once every
// receiptAgain, until it is priced.
const (
	receiptWait  = 2 * time.Hour
	receiptAgain = 12 * time.Hour
)

// waitsForReceipt says whether o is closed and nobody has sent its receipt
// or typed its prices yet. A receipt that didn't match counts as sent.
func waitsForReceipt(o *Order) bool {
	return o.Status == StatusClosed && o.Receipt == nil && len(o.Prices) == 0
}

// remindReceipt asks o's initiator, privately, to send its receipt. The time
// is recorded even if sending fails, so it isn't retried every tick.
func (svc *Service) remindReceipt(ctx context.Context, o *Order) {
	o.ReceiptRemindedAt = svc.now()
	svc.save(o)
	if o.InitiatorID == "" || isDevAccount(o.InitiatorID) {
		return
	}
	text := fmt.Sprintf("🧾 The %s order you closed has no receipt yet. Send a photo of it in the group, or type the prices there (\"1 is 85, 2 is 15\") and the total (\"total 612, delivery 25\"), so I can split it.", o.Restaurant)
	if _, err := svc.msg.SendText(ctx, o.InitiatorID, text); err != nil {
		// Telegram bots can only write to people who started them.
		svc.log.Warn("receipt reminder not delivered", "order", o.ref(), "impact", "initiator not reminded", "err", err)
		return
	}
	svc.log.Info("receipt reminder sent privately", "order", o.ref(), "account", o.InitiatorID)
}

// beforeToday says whether t is on an earlier day than now (bot location):
// scheduled reminders start the day after an order or request is made.
func (svc *Service) beforeToday(t, now time.Time) bool {
	y, m, d := now.In(svc.loc).Date()
	return t.Before(time.Date(y, m, d, 0, 0, 0, 0, svc.loc))
}

// remindChat sends one chat its payment reminders: one message per order
// there that someone still owes on, so a 👍 on it pays the reactor's shares
// of that order. It reports whether there was anything to send.
func (svc *Service) remindChat(ctx context.Context, chatID string) bool {
	return svc.remindOrders(ctx, chatID, owes)
}

// remindOrders sends the payment reminders of the orders in a chat that
// which picks, which must only pick orders someone still owes on.
func (svc *Service) remindOrders(ctx context.Context, chatID string, which func(*Order) bool) bool {
	owing := svc.ordersIn(chatID, which)
	if len(owing) == 0 {
		return false
	}
	svc.orient(ctx, chatID)
	svc.linkShares(ctx, chatID, owing)
	links := svc.payLinks(chatID)
	for _, o := range owing {
		svc.remindOrder(ctx, o, links[o.InitiatorID])
	}
	return true
}

// remindOrder sends the payment reminder of one order, mentioning who owes.
// It reports whether it was sent.
func (svc *Service) remindOrder(ctx context.Context, o *Order, payLink string) bool {
	var ids []string
	text, listed := reminderText(o, svc.initiator(o), svc.shareMention(o, &ids), payLink)
	id, err := svc.msg.SendMentions(ctx, o.ChatID, text, ids, false)
	if err != nil {
		svc.log.Error("send payment reminder failed", "chat", o.ChatID, "order", o.ref(), "impact", "no reminder for this order this time", "err", err)
		return false
	}
	svc.log.Info("payment reminder sent", "chat", o.ChatID, "order", o.ref(), "unpaid", len(listed),
		"mentioned", len(ids), "reminder_msg", id)
	for _, s := range listed {
		s.Reminders = append(s.Reminders, id)
	}
	svc.save(o)
	return true
}
