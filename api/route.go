package api

import "slices"

// ordersIn is chatID's orders that keep accepts, oldest first.
func (svc *Service) ordersIn(chatID string, keep func(*Order) bool) []*Order {
	return filter(svc.orders, func(o *Order) bool { return o.ChatID == chatID && keep(o) })
}

func filter(orders []*Order, keep func(*Order) bool) []*Order {
	var out []*Order
	for _, o := range orders {
		if keep(o) {
			out = append(out, o)
		}
	}
	return out
}

// active is chatID's orders still before the split: open or closed.
func (svc *Service) active(chatID string) []*Order { return svc.ordersIn(chatID, isActive) }

func isActive(o *Order) bool { return o.Status == StatusOpen || o.Status == StatusClosed }

func isSplit(o *Order) bool { return o.Status == StatusSplit }

// byReply is the order m replies to, or nil: a reply to its first message,
// to anyone's items or changes, or to the bot's list or summary.
func byReply(m Message, orders []*Order) *Order {
	id := m.ReplyToMsgID
	if id == "" {
		return nil
	}
	for _, o := range orders {
		if o.StartMsgID == id || o.SummaryMsgID == id || o.ListMsgID == id || slices.Contains(o.MsgIDs, id) {
			return o
		}
	}
	return nil
}

// route picks the order a message is about: the order replied to, else the
// one the LLM named, else the only active order the intent fits (its
// intentRule's routeTo).
//
// When it can't tell, it returns the orders it could be (to ask the sender).
func (svc *Service) route(m Message, in Interpretation, active []*Order) (*Order, []*Order) {
	if o := byReply(m, active); o != nil {
		return o, nil
	}
	if status := intentRules[in.Intent].routeTo; status != "" {
		if fit := filter(active, func(o *Order) bool { return o.Status == status }); len(fit) > 0 {
			active = fit
		}
	}
	if ref := norm(in.OrderRef); ref != "" {
		matches := filter(active, func(o *Order) bool { return norm(o.Restaurant) == ref })
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return nil, matches
		}
	}
	if len(active) == 1 {
		return active[0], nil
	}
	return nil, active
}

// context is what the LLM is told along with m.
func (svc *Service) context(m Message, active []*Order) Context {
	c := Context{BotUsername: svc.username, Message: m.Text}
	if o := byReply(m, active); o != nil {
		c.ReplyToOrder = o.Restaurant
	}
	c.KnownRestaurants = svc.restaurants()
	for _, o := range active {
		oc := svc.orderContext(o.Restaurant, o.Status, o.combined())
		if o.Receipt != nil {
			oc.ReceiptMismatch = &o.Receipt.Mismatch
		}
		c.Orders = append(c.Orders, oc)
	}
	return c
}

// orderContext describes one order to the LLM: its lines and what the bot
// knows about the restaurant.
func (svc *Service) orderContext(restaurant, status string, lines []*combinedLine) OrderContext {
	menu := svc.menu(restaurant)
	oc := OrderContext{Ref: restaurant, Status: status, Lines: []CombinedLine{},
		KnownItems: menu.items, Aliases: menu.aliases}
	for _, cl := range lines {
		oc.Lines = append(oc.Lines, cl.CombinedLine)
	}
	return oc
}
