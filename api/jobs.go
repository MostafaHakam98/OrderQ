package api

import (
	"context"
	"strings"
	"time"
)

// Tick runs the timed jobs: auto-close, the daily reminder, Instapay
// reminders, and deleting settled or expired orders.
// Call it every few seconds.
func (svc *Service) Tick(ctx context.Context) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("tick")()
	now := svc.now()

	for _, o := range svc.orders {
		if o.Status != StatusOpen {
			continue
		}
		closesAt := o.ClosesAt
		if closesAt.IsZero() { // no cutoff given: the configured default
			closesAt = o.CreatedAt.Add(svc.defaultCutoff)
		}
		if now.Before(closesAt) {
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
func (svc *Service) pickReminder(after time.Time) time.Time {
	day := after.In(svc.loc)
	for i := 0; ; i++ {
		d := day.AddDate(0, 0, i)
		start := time.Date(d.Year(), d.Month(), d.Day(), 10, 0, 0, 0, svc.loc)
		t := start.Add(time.Duration(svc.rnd.Int64N(int64(9 * time.Hour))))
		if t.After(after) {
			return t
		}
	}
}

// remind sends the daily payment reminder to every chat where someone owes.
func (svc *Service) remind(ctx context.Context) {
	seen := map[string]bool{}
	for _, o := range svc.orders {
		if owes(o) && !seen[o.ChatID] {
			seen[o.ChatID] = true
			svc.remindChat(ctx, o.ChatID)
		}
	}
}

// remindChat sends one chat its payment reminder, listing every order there
// that someone still owes on. It reports whether there was anything to send.
func (svc *Service) remindChat(ctx context.Context, chatID string) bool {
	owing := svc.ordersIn(chatID, owes)
	if len(owing) == 0 {
		return false
	}
	svc.orient(ctx, chatID)
	svc.linkShares(chatID, owing)
	mn, canMention := svc.msg.(Mentioner)
	debtor := shareName
	var ids []string
	if canMention {
		debtor = func(s *Share) string {
			if s.AccountID == "" || strings.HasPrefix(s.AccountID, "dev:") {
				return shareName(s) // nobody to mention: the name as written
			}
			m, ok := svc.members[chatID][s.AccountID]
			if !ok {
				m = Member{ID: s.AccountID, Name: s.Name, Username: s.Username}
			}
			ids = append(ids, s.AccountID)
			return mn.MentionText(m)
		}
	}
	links, _ := svc.st.PayLinks(chatID)
	text, listed := reminderText(owing, svc.initiator, debtor, func(o *Order) string { return links[o.InitiatorID] })
	var id string
	var err error
	if canMention {
		id, err = mn.SendMentions(ctx, chatID, text, ids, false)
	} else {
		id, err = svc.msg.SendText(ctx, chatID, text)
	}
	if err != nil {
		svc.log.Error("send payment reminder failed", "chat", chatID, "orders", len(owing), "impact", "no reminder today", "err", err)
		return true
	}
	svc.log.Info("payment reminder sent", "chat", chatID, "orders", len(owing), "unpaid", len(listed),
		"mentioned", len(ids), "reminder_msg", id)
	for _, s := range listed {
		s.Reminders = append(s.Reminders, id)
	}
	for _, o := range owing {
		svc.save(o)
	}
	return true
}
