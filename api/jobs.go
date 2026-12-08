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

// Tick runs the timed jobs: auto-close, the daily reminder, Instapay and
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
		svc.nextReminder = svc.pickReminder(now)
		svc.log.Info("next payment reminder", "at", svc.nextReminder)
	}
	if !now.Before(svc.nextReminder) {
		svc.remind(ctx)
		d := now.In(svc.loc).AddDate(0, 0, 1)
		svc.nextReminder = svc.pickReminder(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, svc.loc))
		svc.log.Info("next payment reminder", "at", svc.nextReminder)
	}

	svc.remindRequests(ctx, now)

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

// settled orders are done with: cancelled, or split and everyone has paid.
// They are deleted settledFor after settling (see docs/data-retention.md).
func settled(o *Order) bool {
	return o.Status == StatusCancelled || (isSplit(o) && unpaid(o) == 0)
}

// owes says whether someone still owes money on o.
func owes(o *Order) bool { return isSplit(o) && unpaid(o) > 0 }

// The daily payment reminder goes out at a random time in these hours.
const (
	reminderDayStart = 10
	reminderDayEnd   = 19
)

// pickReminder picks a random time in reminder hours (bot location), today
// if still ahead of after, otherwise tomorrow.
func (svc *Service) pickReminder(after time.Time) time.Time {
	day := after.In(svc.loc)
	for i := 0; ; i++ {
		d := day.AddDate(0, 0, i)
		start := time.Date(d.Year(), d.Month(), d.Day(), reminderDayStart, 0, 0, 0, svc.loc)
		t := start.Add(time.Duration(svc.rnd.Int64N(int64((reminderDayEnd - reminderDayStart) * time.Hour))))
		if t.After(after) {
			return t
		}
	}
}

// remind sends the daily payment reminder to every chat where someone owes,
// and reminds again the initiators of closed orders still without a receipt.
func (svc *Service) remind(ctx context.Context) {
	seen := map[string]bool{}
	for _, o := range svc.orders {
		if owes(o) && !seen[o.ChatID] {
			seen[o.ChatID] = true
			svc.remindChat(ctx, o.ChatID)
		}
	}
	now := svc.now()
	for _, o := range svc.orders {
		if waitsForReceipt(o) && !o.ReceiptRemindedAt.IsZero() && !now.Before(o.ReceiptRemindedAt.Add(receiptAgain)) {
			svc.remindReceipt(ctx, o)
		}
	}
}

// The initiator of a closed order is reminded privately to send its receipt
// receiptWait after closing, then with the daily reminder, at most once every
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

// remindChat sends one chat its payment reminders: one message per order
// there that someone still owes on, so a 👍 on it pays the reactor's shares
// of that order. It reports whether there was anything to send.
func (svc *Service) remindChat(ctx context.Context, chatID string) bool {
	owing := svc.ordersIn(chatID, owes)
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
func (svc *Service) remindOrder(ctx context.Context, o *Order, payLink string) {
	var ids []string
	debtor := func(s *Share) string {
		if s.AccountID == "" || isDevAccount(s.AccountID) { // nobody to mention: the name as written
			return atName(Member{Name: s.Name, Username: s.Username})
		}
		m, ok := svc.members[o.ChatID][s.AccountID]
		if !ok {
			m = Member{ID: s.AccountID, Name: s.Name, Username: s.Username}
		}
		if !slices.Contains(ids, s.AccountID) {
			ids = append(ids, s.AccountID)
		}
		return svc.msg.MentionText(m)
	}
	text, listed := reminderText(o, svc.initiator(o), debtor, payLink)
	id, err := svc.msg.SendMentions(ctx, o.ChatID, text, ids, false)
	if err != nil {
		svc.log.Error("send payment reminder failed", "chat", o.ChatID, "order", o.ref(), "impact", "no reminder for this order today", "err", err)
		return
	}
	svc.log.Info("payment reminder sent", "chat", o.ChatID, "order", o.ref(), "unpaid", len(listed),
		"mentioned", len(ids), "reminder_msg", id)
	for _, s := range listed {
		s.Reminders = append(s.Reminders, id)
	}
	svc.save(o)
}
