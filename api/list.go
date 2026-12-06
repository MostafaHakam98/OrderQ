package api

import (
	"context"
	"strings"
)

// handleList handles a "<Restaurant> order [cutoff]:" list. It opens the order
// if needed and reads known lines itself; only unknown lines go to the LLM.
// forced is the order picked in answer to "which order?" (or nil).
func (svc *Service) handleList(ctx context.Context, m Message, rl rawList, forced *Order) {
	original := rl
	var expanded []string
	for _, l := range rl.Lines {
		expanded = append(expanded, expandVariants(l)...)
	}
	rl.Lines = expanded
	name := svc.canonicalRestaurant(rl.Restaurant)
	active := svc.active(m.ChatID)
	o := forced
	if o == nil {
		o = svc.byReply(m, active)
	}
	if o == nil {
		var same []*Order
		for _, x := range active {
			if norm(x.Restaurant) == norm(name) {
				same = append(same, x)
			}
		}
		switch len(same) {
		case 0:
		case 1:
			o = same[0]
		default:
			svc.askWhichOrder(ctx, &pendingChoice{msg: m, kind: "list", list: original, orders: same})
			return
		}
	}
	if o != nil && !svc.isOpen(ctx, m, o) {
		return
	}

	known := svc.lookup(name, o)
	lines := make([]ItemLine, len(rl.Lines))
	var unknown []int
	for i, raw := range rl.Lines {
		if l, ok := parseLine(raw, known); ok {
			lines[i] = l
		} else {
			unknown = append(unknown, i)
		}
	}
	phrases := map[string]string{}
	if len(unknown) > 0 {
		var sb strings.Builder
		sb.WriteString(name + " order:\n")
		for _, i := range unknown {
			sb.WriteString(rl.Lines[i] + "\n")
		}
		c := svc.context(Message{Text: sb.String()}, active)
		if o == nil {
			c.Orders = append(c.Orders, svc.orderContext(name, StatusOpen, nil))
		}
		in, err := svc.interpret(ctx, m, c)
		if err != nil {
			svc.fail(ctx, m, "I couldn't reach the language model. Please send it again in a bit.")
			return
		}
		if len(in.Lines) == 0 || (!in.Confident && len(in.Lines) != len(unknown)) {
			svc.log.Warn("llm misread list", "unknown_lines", len(unknown), "llm_lines", len(in.Lines), "confident", in.Confident)
			svc.fail(ctx, m, "I couldn't read some lines of that list.")
			return
		}
		if len(in.Lines) == len(unknown) {
			for j, i := range unknown {
				lines[i] = in.Lines[j]
				learnPhrase(rl.Lines[i], in.Lines[j], phrases)
			}
		} else { // the LLM merged or split lines: use its reading, but don't learn from it
			svc.log.Debug("llm merged or split list lines", "unknown_lines", len(unknown), "llm_lines", len(in.Lines))
			var merged []ItemLine
			for i, l := range lines {
				if l.Item != "" || !contains(unknown, i) {
					merged = append(merged, l)
				}
			}
			lines = append(merged, in.Lines...)
		}
	}

	opened := o == nil
	if o == nil {
		o = svc.newOrder(m, name)
	}
	if rl.HasCutoff {
		o.ClosesAt = cutoffTime(svc.now(), svc.loc, rl.Hour, rl.Min)
	}
	if o.Phrases == nil {
		o.Phrases = map[string]string{}
	}
	for k, v := range phrases {
		o.Phrases[k] = v
	}
	svc.learnOwnNames(m, listNames(lines))
	reaction := ReactOK
	if o.mergeList(lines, m.From, svc.resolver(o.ChatID)) {
		reaction = ReactLook
		svc.reason(m, keptOthers)
	}
	svc.save(o)
	if opened {
		svc.log.Info("order opened", "order", o.ref(), "via", "list", "closes", closesLog(o, svc.defaultCutoff))
	}
	svc.log.Info("list applied", "order", o.ref(), "list_lines", len(lines), "read_by_llm", len(unknown),
		"order_lines", len(o.Lines), "kept_others", reaction == ReactLook)
	svc.react(ctx, m.ChatID, m.MsgID, reaction)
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
	for k, v := range menu.aliases {
		m[phraseKey(k)] = v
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

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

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
	if mn.items, err = svc.st.Items(restaurant); err != nil {
		svc.log.Error("store: load items failed", "restaurant", restaurant, "impact", "known item names not used", "err", err)
	}
	if mn.aliases, err = svc.st.Aliases(restaurant); err != nil {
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
