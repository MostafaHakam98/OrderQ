package api

// ordersIn is chatID's orders that keep accepts, oldest first.
func (svc *Service) ordersIn(chatID string, keep func(*Order) bool) []*Order {
	var out []*Order
	for _, o := range svc.orders {
		if o.ChatID == chatID && keep(o) {
			out = append(out, o)
		}
	}
	return out
}

// active is chatID's orders still before the split: open or closed.
func (svc *Service) active(chatID string) []*Order { return svc.ordersIn(chatID, isActive) }

func isActive(o *Order) bool { return o.Status == StatusOpen || o.Status == StatusClosed }

func isSplit(o *Order) bool { return o.Status == StatusSplit }

func (svc *Service) byReply(m Message, orders []*Order) *Order {
	if m.ReplyToMsgID == "" {
		return nil
	}
	for _, o := range orders {
		if o.StartMsgID == m.ReplyToMsgID || o.SummaryMsgID == m.ReplyToMsgID {
			return o
		}
	}
	return nil
}

// route picks the order a message is about: the order replied to, else the
// one the LLM named, else the only active order the intent fits (items and
// "close" fit open orders, prices and totals fit closed ones).
//
// When it can't tell, it returns the orders it could be (to ask the sender).
func (svc *Service) route(m Message, in Interpretation, active []*Order) (*Order, []*Order) {
	if o := svc.byReply(m, active); o != nil {
		return o, nil
	}
	fits := map[string]string{IntentOrderList: StatusOpen, IntentOrderChanges: StatusOpen, IntentClose: StatusOpen,
		IntentSetPrices: StatusClosed, IntentSetTotal: StatusClosed}
	if status, ok := fits[in.Intent]; ok {
		var filtered []*Order
		for _, o := range active {
			if o.Status == status {
				filtered = append(filtered, o)
			}
		}
		if len(filtered) > 0 {
			active = filtered
		}
	}
	if ref := norm(in.OrderRef); ref != "" {
		var matches []*Order
		for _, o := range active {
			if norm(o.Restaurant) == ref {
				matches = append(matches, o)
			}
		}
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

func (svc *Service) context(m Message, active []*Order) Context {
	c := Context{BotUsername: svc.username, Message: m.Text}
	if o := svc.byReply(m, active); o != nil {
		c.ReplyToOrder = o.Restaurant
	}
	c.KnownRestaurants = svc.restaurants()
	for _, o := range active {
		c.Orders = append(c.Orders, svc.orderContext(o.Restaurant, o.Status, o.combined()))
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
