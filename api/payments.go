package api

import (
	"context"
	"fmt"
	"math/big"
	"slices"
)

// postSplit computes the shares and posts (or edits) the split message. With
// learnNames, the first split also stores the order's item names (used for
// typed prices; receipts teach official names instead).
func (svc *Service) postSplit(ctx context.Context, o *Order, learnNames bool) error {
	shares, err := svc.computeShares(o)
	if err != nil {
		return err
	}
	old := map[string]*Share{}
	for _, s := range o.Shares {
		old[s.Key] = s
	}
	for _, s := range shares {
		if p, ok := old[s.Key]; ok {
			s.Paid, s.Reminders = p.Paid, p.Reminders
		}
	}
	markInitiatorPaid(o.InitiatorID, shares)
	o.Shares = shares
	first := o.Status != StatusSplit
	o.Status = StatusSplit
	if first {
		id, err := svc.msg.SendText(ctx, o.ChatID, svc.splitText(o))
		if err != nil {
			svc.log.Error("send split failed", "order", o.ref(), "impact", "split not posted", "err", err)
			return fmt.Errorf("sending failed")
		}
		o.SplitMsgID = id
		if learnNames {
			svc.learn(o)
		}
	} else if err := svc.msg.EditText(ctx, o.ChatID, o.SplitMsgID, svc.splitText(o)); err != nil {
		svc.log.Error("edit split failed", "order", o.ref(), "impact", "split message shows old amounts", "err", err)
	}
	svc.save(o)
	event := "split updated"
	if first {
		event = "split posted"
	}
	svc.log.Info(event, "order", o.ref(), "shares", len(o.Shares), "unpaid", unpaid(o), "split_msg", o.SplitMsgID)
	return nil
}

func (svc *Service) computeShares(o *Order) ([]*Share, error) {
	resolve := svc.resolver(o.ChatID)
	type person struct {
		share *Share
		own   *big.Rat
	}
	var people []*person
	byKey := map[string]*person{}
	get := func(key, name, account string) *person {
		if p, ok := byKey[key]; ok {
			return p
		}
		p := &person{share: &Share{Key: key, Name: name, AccountID: account}, own: new(big.Rat)}
		if m, ok := svc.members[o.ChatID][account]; ok {
			p.share.Username = m.Username
		}
		byKey[key] = p
		people = append(people, p)
		return p
	}
	for _, l := range o.Lines {
		unit, ok := o.Prices[norm(l.Item)]
		if !ok {
			return nil, fmt.Errorf("no price for %s", l.Item)
		}
		if len(l.Names) == 0 {
			p := get("a:"+l.OwnerID, l.OwnerName, l.OwnerID)
			p.own.Add(p.own, new(big.Rat).Mul(unit, big.NewRat(int64(l.Qty), 1)))
			continue
		}
		for i, part := range lineShares(l, unit) {
			n := l.Names[i]
			id := resolve(n.Name)
			key := "n:" + norm(n.Name)
			if id != "" {
				key = "a:" + id
			}
			p := get(key, n.Name, id)
			p.own.Add(p.own, part)
		}
	}
	own := make([]*big.Rat, len(people))
	for i, p := range people {
		own[i] = p.own
	}
	amounts, err := splitAmounts(own, o.Total, o.Delivery)
	if err != nil {
		return nil, err
	}
	var out []*Share
	for i, p := range people {
		if p.own.Sign() > 0 {
			p.share.Amount = amounts[i]
			out = append(out, p.share)
		}
	}
	return out, nil
}

// learn stores the restaurant, its item names, and aliases from renamed items.
func (svc *Service) learn(o *Order) {
	var items []string
	aliases := map[string]string{}
	for _, c := range o.combined() {
		items = append(items, c.Item)
		for _, l := range c.lines {
			if l.Original != "" && norm(l.Original) != c.key {
				aliases[l.Original] = c.Item
			}
		}
	}
	if err := svc.st.Learn(o.Restaurant, items, aliases); err != nil {
		svc.log.Error("store: learn items failed", "order", o.ref(), "impact", "item names not remembered", "err", err)
	}
}

// HandleReaction handles 👍 added to / removed from a split message.
func (svc *Service) HandleReaction(ctx context.Context, r Reaction) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("reaction", "chat", r.ChatID, "msg", r.MsgID)()
	svc.log.Debug("reaction in", "emoji", r.Emoji, "added", r.Added)
	svc.reaction(ctx, r)
}

func (svc *Service) reaction(ctx context.Context, r Reaction) {
	if r.From.ID == "" {
		return
	}
	svc.orient(ctx, r.ChatID)
	svc.remember(r.ChatID, r.From)
	if svc.closeRequest(r) {
		return
	}
	if r.Emoji != ReactOK || svc.reminderPaid(ctx, r) {
		return
	}
	splits := svc.ordersIn(r.ChatID, func(o *Order) bool { return isSplit(o) && o.SplitMsgID == r.MsgID })
	if len(splits) == 0 {
		return
	}
	o := splits[len(splits)-1]
	if s := svc.shareFor(o, r.From); s != nil {
		svc.setPaid(ctx, o, s, r.Added, "split")
	} else {
		svc.log.Warn("thumbs-up matched no share", "order", o.ref(), "from", r.From.ID,
			"impact", "payment not recorded; the person may need to say \"I'm <name>\"")
	}
}

func (svc *Service) shareFor(o *Order, m Member) *Share {
	for _, s := range o.Shares {
		if s.AccountID == m.ID {
			return s
		}
	}
	links, _ := svc.st.NameLinks(o.ChatID)
	var match *Share
	for _, s := range o.Shares {
		if s.AccountID != "" {
			continue
		}
		if links[norm(s.Name)] == m.ID || nameMatches(norm(s.Name), m) {
			if match != nil {
				return nil // ambiguous
			}
			match = s
		}
	}
	if match != nil {
		match.AccountID, match.Username = m.ID, m.Username
	}
	return match
}

// markInitiatorPaid marks the initiator's own share paid: they paid the
// restaurant, so they don't owe themselves.
func markInitiatorPaid(initiatorID string, shares []*Share) {
	for _, s := range shares {
		if s.AccountID != "" && s.AccountID == initiatorID {
			s.Paid = true
		}
	}
}

// reminderPaid handles a 👍 added to (or removed from) a payment reminder: it
// marks paid (or unpaid) every share of the reactor's that the reminder
// listed. It reports whether the message was a payment reminder.
func (svc *Service) reminderPaid(ctx context.Context, r Reaction) bool {
	found, matched := false, false
	for _, o := range svc.ordersIn(r.ChatID, isSplit) {
		listed := false
		for _, s := range o.Shares {
			listed = listed || slices.Contains(s.Reminders, r.MsgID)
		}
		if !listed {
			continue
		}
		found = true
		if s := svc.shareFor(o, r.From); s != nil && slices.Contains(s.Reminders, r.MsgID) {
			svc.setPaid(ctx, o, s, r.Added, "reminder")
			matched = true
		}
	}
	if found && !matched {
		svc.log.Warn("thumbs-up matched no share", "from", r.From.ID,
			"impact", "payment not recorded; the person may need to say \"I'm <name>\"")
	}
	return found
}

// setPaid marks a share paid or unpaid and updates the split message. The
// initiator's share stays paid: they paid the restaurant.
// via says which message the 👍 was on, for the log.
func (svc *Service) setPaid(ctx context.Context, o *Order, s *Share, paid bool, via string) {
	if s.Paid == paid || s.AccountID == o.InitiatorID {
		return
	}
	s.Paid = paid
	svc.save(o)
	event := "marked paid"
	if !paid {
		event = "marked unpaid"
	}
	svc.log.Info(event, "order", o.ref(), "share", s.Key, "via", via, "unpaid", unpaid(o))
	if err := svc.msg.EditText(ctx, o.ChatID, o.SplitMsgID, svc.splitText(o)); err != nil {
		svc.log.Error("edit split failed", "order", o.ref(), "impact", "split message shows old payments", "err", err)
	}
}

func unpaid(o *Order) int {
	n := 0
	for _, s := range o.Shares {
		if !s.Paid {
			n++
		}
	}
	return n
}
