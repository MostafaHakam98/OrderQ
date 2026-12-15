package api

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// postSplit computes the shares of a priced order and posts the split
// message. An order is split once: after that it only collects payments.
func (svc *Service) postSplit(ctx context.Context, o *Order) error {
	shares, err := svc.computeShares(o)
	if err != nil {
		return err
	}
	o.Shares = shares
	text, ids := svc.splitText(o)
	id, err := svc.msg.SendMentions(ctx, o.ChatID, text, ids, false)
	if err != nil {
		svc.log.Error("send split failed", "order", o.ref(), "impact", "split not posted", "err", err)
		return fmt.Errorf("sending failed")
	}
	o.Status, o.SplitMsgID, o.Receipt = StatusSplit, id, nil
	svc.save(o)
	svc.log.Info("split posted", "order", o.ref(), "shares", len(o.Shares), "unpaid", unpaid(o), "split_msg", o.SplitMsgID)
	return nil
}

// showSplit updates o's split message; impact says what is wrong if it can't.
func (svc *Service) showSplit(ctx context.Context, o *Order, impact string) {
	text, ids := svc.splitText(o)
	if err := svc.msg.EditMentions(ctx, o.ChatID, o.SplitMsgID, text, ids); err != nil {
		svc.log.Error("edit split failed", "order", o.ref(), "impact", impact, "err", err)
	}
}

func (svc *Service) computeShares(o *Order) ([]*Share, error) {
	resolve := svc.resolver(o.ChatID)
	type person struct {
		share *Share
		own   *big.Rat
		items map[string]*ShareItem // norm(item) ->
	}
	var people []*person
	byKey := map[string]*person{}
	get := func(key, name, account string) *person {
		if p, ok := byKey[key]; ok {
			return p
		}
		p := &person{share: &Share{Key: key, Name: name}, own: new(big.Rat), items: map[string]*ShareItem{}}
		if account != "" {
			o.claim(p.share, svc.member(o.ChatID, account))
		}
		byKey[key] = p
		people = append(people, p)
		return p
	}
	add := func(p *person, item string, units, cost *big.Rat) {
		p.own.Add(p.own, cost)
		it, ok := p.items[norm(item)]
		if !ok {
			it = &ShareItem{Item: item, Units: new(big.Rat), Cost: new(big.Rat)}
			p.items[norm(item)] = it
			p.share.Items = append(p.share.Items, it)
		}
		it.Units.Add(it.Units, units)
		it.Cost.Add(it.Cost, cost)
	}
	for _, l := range o.Lines {
		unit, ok := o.Prices[norm(l.Item)]
		if !ok {
			return nil, fmt.Errorf("no price for %s", l.Item)
		}
		if len(l.Names) == 0 {
			p := get(personKey(l.OwnerID, l.OwnerName), l.OwnerName, l.OwnerID)
			units := big.NewRat(int64(l.Qty), 1)
			add(p, l.Item, units, new(big.Rat).Mul(unit, units))
			continue
		}
		// The names must pay exactly the line's cost: counts that add up to
		// more than its qty ("amged 3, islam" on a line cut to 2) would
		// charge more, and the excess would come off everyone's fees.
		parts := lineShares(l, unit)
		paid := new(big.Rat)
		for _, part := range parts {
			paid.Add(paid, part)
		}
		if paid.Cmp(new(big.Rat).Mul(unit, big.NewRat(int64(l.Qty), 1))) != 0 {
			return nil, fmt.Errorf("%s has %d, but its names (%s) count more", l.Item, l.Qty, l.who())
		}
		units := lineShares(l, big.NewRat(1, 1))
		for i, part := range parts {
			n := l.Names[i]
			id := resolve(n.Name)
			p := get(personKey(id, n.Name), n.Name, id)
			add(p, l.Item, units[i], part)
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

// personKey identifies who a share is for: their account, else the name
// written in the order.
func personKey(accountID, name string) string {
	if accountID != "" {
		return "a:" + accountID
	}
	return "n:" + norm(name)
}

// claim gives share s to account m. The initiator's own share is paid: they
// paid the restaurant.
func (o *Order) claim(s *Share, m Member) {
	s.Key, s.AccountID, s.Username = personKey(m.ID, s.Name), m.ID, m.Username
	if m.ID == o.InitiatorID {
		s.Paid = true
	}
}

// HandleReaction handles one reaction added or removed.
func (svc *Service) HandleReaction(ctx context.Context, r Reaction) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("reaction", "chat", r.ChatID, "msg", r.MsgID)()
	svc.log.Debug("reaction in", "emoji", r.Emoji, "added", r.Added)
	svc.reaction(ctx, r)
}

// reaction handles r: closing an Instapay request, or marking payments from
// a split message or a payment reminder.
func (svc *Service) reaction(ctx context.Context, r Reaction) {
	if r.From.ID == "" {
		return
	}
	r.Emoji = baseEmoji(r.Emoji) // 👍🏽 pays like 👍
	svc.orient(ctx, r.ChatID)
	svc.remember(r.ChatID, r.From)
	if svc.closeRequest(r) || r.Emoji != ReactOK {
		return
	}
	// The split message pays the reactor's shares of its order; a payment
	// reminder pays every share of theirs it listed.
	found, matched := false, false
	for _, o := range svc.ordersIn(r.ChatID, isSplit) {
		onSplit := o.SplitMsgID == r.MsgID
		onReminder := slices.ContainsFunc(o.Shares, func(s *Share) bool { return slices.Contains(s.Reminders, r.MsgID) })
		if !onSplit && !onReminder {
			continue
		}
		found = true
		shares := svc.sharesOf(ctx, o, r.From)
		via := "split"
		if !onSplit {
			via = "reminder"
			shares = slices.DeleteFunc(shares, func(s *Share) bool { return !slices.Contains(s.Reminders, r.MsgID) })
		}
		if len(shares) == 0 {
			continue
		}
		matched = true
		svc.setPaid(ctx, o, shares, r.Added, via)
	}
	if found && !matched {
		svc.log.Warn("thumbs-up matched no share", "from", r.From.ID,
			"impact", "payment not recorded; the person may need to say \"I'm <name>\"")
	}
}

// baseEmoji is emoji without skin tones or the emoji presentation selector.
func baseEmoji(emoji string) string {
	return strings.Map(func(r rune) rune {
		if r == '\uFE0F' || (r >= 0x1F3FB && r <= 0x1F3FF) {
			return -1
		}
		return r
	}, emoji)
}

// sharesOf is m's shares of o: those with their account (their own lines,
// and written names linked to them), else the only one whose written name is
// linked to them or fits them (which it then claims).
func (svc *Service) sharesOf(ctx context.Context, o *Order, m Member) []*Share {
	if own := slices.DeleteFunc(slices.Clone(o.Shares), func(s *Share) bool { return s.AccountID != m.ID }); len(own) > 0 {
		return own
	}
	if m.Name == "" && m.Username == "" {
		m = svc.member(o.ChatID, m.ID) // a reaction may come without the profile name
	}
	links := svc.nameLinks(o.ChatID)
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
	if match == nil {
		return nil
	}
	svc.claim(ctx, o, match, m)
	return []*Share{match}
}

// claim gives share s of o to account m (see Order.claim) and saves that,
// updating the split if it made the share paid.
func (svc *Service) claim(ctx context.Context, o *Order, s *Share, m Member) {
	wasPaid := s.Paid
	o.claim(s, m)
	svc.save(o)
	svc.log.Info("share linked to account", "order", o.ref(), "share", s.Key, "paid", s.Paid)
	if s.Paid != wasPaid {
		svc.showSplit(ctx, o, "split message shows old payments")
	}
}

// SetPaid marks the share with key shareKey of order orderID paid or unpaid
// from outside the chat (a manager in OrderQ), as a 👍 would: the split
// message is updated and reminders follow. It returns whether the share is
// paid now, which differs from paid when the bot keeps it (the initiator's
// share stays paid).
func (svc *Service) SetPaid(ctx context.Context, orderID int64, shareKey string, paid bool, via string) (bool, error) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	defer svc.scope("payment", "via", via)()
	for _, o := range svc.orders {
		if o.ID != orderID {
			continue
		}
		if o.Status != StatusSplit {
			return false, fmt.Errorf("order %s is %s, not split", o.ref(), o.Status)
		}
		for _, s := range o.Shares {
			if s.Key == shareKey {
				svc.setPaid(ctx, o, []*Share{s}, paid, via)
				return s.Paid, nil
			}
		}
		return false, fmt.Errorf("order %s has no share %s", o.ref(), shareKey)
	}
	return false, fmt.Errorf("no order %d", orderID)
}

// setPaid marks shares of o paid or unpaid and updates the split message.
// The initiator's shares stay paid: they paid the restaurant.
// via says which message the 👍 was on, for the log.
func (svc *Service) setPaid(ctx context.Context, o *Order, shares []*Share, paid bool, via string) {
	var changed []string
	for _, s := range shares {
		if s.Paid != paid && s.AccountID != o.InitiatorID {
			s.Paid = paid
			changed = append(changed, s.Key)
		}
	}
	if len(changed) == 0 {
		return
	}
	svc.save(o)
	event := "marked paid"
	if !paid {
		event = "marked unpaid"
	}
	svc.log.Info(event, "order", o.ref(), "shares", strings.Join(changed, ","), "via", via, "unpaid", unpaid(o))
	svc.showSplit(ctx, o, "split message shows old payments")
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
