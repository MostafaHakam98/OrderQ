package api

// What the bot learns about restaurants: their names, official item names,
// and the phrases a group uses for them. Lines it already knows are read
// without the LLM.

import "math/big"

// menu is what the bot has learned about a restaurant from past orders.
type menu struct {
	items   []string          // official item names
	aliases map[string]string // phrase -> official item name
}

// menu loads what the bot knows about restaurant. A store error is logged and
// leaves that part empty: the order still works, only with less known.
func (svc *Service) menu(restaurant string) menu {
	var mn menu
	var err error
	if mn.items, err = svc.st.Items(norm(restaurant)); err != nil {
		svc.log.Error("store: load items failed", "restaurant", restaurant, "impact", "known item names not used", "err", err)
	}
	if mn.aliases, err = svc.st.Aliases(norm(restaurant)); err != nil {
		svc.log.Error("store: load aliases failed", "restaurant", restaurant, "impact", "known aliases not used", "err", err)
	}
	return mn
}

// restaurants is every restaurant the bot has learned (nil on a store error).
func (svc *Service) restaurants() []string {
	rs, err := svc.st.Restaurants()
	if err != nil {
		svc.log.Error("store: load restaurants failed", "impact", "restaurant names not matched to known ones", "err", err)
	}
	return rs
}

// canonicalRestaurant is name as the bot already spells it (learned, or
// from an order it has), else name itself.
func (svc *Service) canonicalRestaurant(name string) string {
	name = clean(name)
	for _, k := range svc.restaurants() {
		if norm(k) == norm(name) {
			return k
		}
	}
	for _, o := range svc.orders {
		if norm(o.Restaurant) == norm(name) {
			return o.Restaurant
		}
	}
	return name
}

// lookup returns known phrases for a restaurant (phraseKey -> item): learned
// official names and aliases, then this order's own phrases (which win, so an
// order keeps using the same spelling).
func (svc *Service) lookup(restaurant string, o *Order) map[string]string {
	m := map[string]string{}
	menu := svc.menu(restaurant)
	for _, it := range menu.items {
		m[phraseKey(it)] = it
	}
	// Aliases learned from typed prices before 2026-12-07 are keyed by
	// norm, not phraseKey; where both forms exist, the phraseKey one is newer.
	aliases := map[string]string{}
	for k, v := range menu.aliases {
		if pk := phraseKey(k); aliases[pk] == "" || k == pk {
			aliases[pk] = v
		}
	}
	for k, v := range aliases {
		m[k] = v
	}
	if o != nil {
		for k, v := range o.Phrases {
			m[k] = v
		}
		for _, l := range o.Lines {
			m[phraseKey(l.Item)] = l.Item
		}
	}
	return m
}

// activeItems is every item text the active orders have or know, so that
// messages mentioning one are worth reading.
func (svc *Service) activeItems(active []*Order) []string {
	var out []string
	for _, o := range active {
		for _, l := range o.Lines {
			out = append(out, l.Item)
		}
		menu := svc.menu(o.Restaurant)
		out = append(out, menu.items...)
		for k := range menu.aliases {
			out = append(out, k)
		}
	}
	return out
}

// learnFromPrices stores the restaurant, the order's item names, and the
// original wording of renamed items as aliases.
func (svc *Service) learnFromPrices(o *Order) {
	items := map[string]string{}
	aliases := map[string]string{}
	prices := map[string]*big.Rat{}
	for _, c := range o.combined() {
		items[c.key] = c.Item
		if p, ok := o.Prices[c.key]; ok {
			prices[c.Item] = p
		}
		for _, l := range c.lines {
			if p := phraseKey(l.Original); p != "" && p != phraseKey(c.Item) {
				aliases[p] = c.Item
			}
		}
	}
	if err := svc.st.Learn(norm(o.Restaurant), o.Restaurant, items, aliases); err != nil {
		svc.log.Error("store: learn items failed", "order", o.ref(), "impact", "item names not remembered", "err", err)
	}
	svc.learnPrices(o, prices)
}

// learnFromReceipt stores official item names and the phrases people used for
// them. official maps a combined line's key to the one receipt item it was
// entirely matched to; other lines (substitutions, lines matched to several
// different items) teach nothing.
func (svc *Service) learnFromReceipt(o *Order, lines []*combinedLine, official map[string]string) {
	items := map[string]string{}
	learned := map[string]string{}
	prices := map[string]*big.Rat{}
	for _, c := range lines {
		off, ok := official[c.key]
		if !ok {
			continue
		}
		items[norm(off)] = off
		if p, ok := o.Prices[c.key]; ok {
			prices[off] = p
		}
		phrases := map[string]bool{phraseKey(c.Item): true}
		for _, l := range c.lines {
			if l.Original != "" {
				phrases[phraseKey(l.Original)] = true
			}
		}
		for p, it := range o.Phrases {
			if norm(it) == c.key {
				phrases[p] = true
			}
		}
		for p := range phrases {
			if p != "" && p != phraseKey(off) {
				learned[p] = off
			}
		}
	}
	if len(items) == 0 {
		return
	}
	if err := svc.st.Learn(norm(o.Restaurant), o.Restaurant, items, learned); err != nil {
		svc.log.Error("store: learn from receipt failed", "order", o.ref(), "impact", "official names not remembered", "err", err)
	}
	svc.learnPrices(o, prices)
}

// learnPrices keeps the unit prices of learned items, if the store can.
func (svc *Service) learnPrices(o *Order, prices map[string]*big.Rat) {
	pl, ok := svc.st.(PriceLearner)
	if !ok || len(prices) == 0 {
		return
	}
	if err := pl.LearnPrices(o.Restaurant, prices); err != nil {
		svc.log.Error("store: learn prices failed", "order", o.ref(), "impact", "item prices not remembered", "err", err)
	}
}
