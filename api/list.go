package api

import (
	"context"
	"strings"
)

// handleList handles a list (see parseList). It opens the order if needed and
// reads known lines itself; only unknown lines go to the LLM. A header with
// no lines only opens the order. forced is the order picked in answer to
// "which order?" (or nil).
func (svc *Service) handleList(ctx context.Context, m Message, rl rawList, forced *Order) {
	name := svc.canonicalRestaurant(rl.Restaurant)
	active := svc.active(m.ChatID)
	o := forced
	if o == nil {
		o = byReply(m, active)
	}
	if o == nil {
		same := filter(active, func(x *Order) bool { return norm(x.Restaurant) == norm(name) })
		switch len(same) {
		case 0:
		case 1:
			o = same[0]
		default:
			svc.askWhichOrder(ctx, m, "list", same, func(ctx context.Context, o *Order) { svc.handleList(ctx, m, rl, o) })
			return
		}
	}
	if o != nil && !svc.takesEdits(o, m) {
		svc.fail(ctx, m, alreadyClosed(o))
		return
	}
	if len(rl.Lines) == 0 {
		if o == nil {
			o = svc.newOrder(m, name)
			svc.log.Info("order opened", "order", o.ref(), "via", "header")
		}
		svc.setListCutoff(m, o, rl, true)
		svc.save(o)
		svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
		return
	}

	var raws []string
	for _, l := range rl.Lines {
		raws = append(raws, expandVariants(l)...)
	}
	known := svc.lookup(name, o)
	lines := make([]ItemLine, len(raws))
	var unknown []int
	for i, raw := range raws {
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
			sb.WriteString(raws[i] + "\n")
		}
		lm := m
		lm.Text = sb.String()
		c := svc.context(lm, active)
		if o == nil {
			c.Orders = append(c.Orders, svc.orderContext(name, StatusOpen, nil))
		}
		in, ok := svc.interpret(ctx, m, c)
		if !ok {
			return
		}
		if len(in.Lines) == 0 {
			in.Lines = addedLines(in.Ops) // some models read one line as "add" changes
		}
		if len(in.Lines) == 0 || (!in.Confident && len(in.Lines) != len(unknown)) {
			svc.log.Warn("llm misread list", "unknown_lines", len(unknown), "llm_lines", len(in.Lines), "confident", in.Confident)
			svc.fail(ctx, m, "I couldn't read some lines of that list.")
			return
		}
		if len(in.Lines) == len(unknown) {
			for j, i := range unknown {
				lines[i] = in.Lines[j]
				learnPhrase(raws[i], in.Lines[j], phrases)
			}
		} else { // the LLM merged or split lines: use its reading, but don't learn from it
			svc.log.Debug("llm merged or split list lines", "unknown_lines", len(unknown), "llm_lines", len(in.Lines))
			var merged []ItemLine
			for _, l := range lines {
				if l.Item != "" {
					merged = append(merged, l)
				}
			}
			lines = append(merged, in.Lines...)
		}
	}

	opened := o == nil
	if opened {
		o = svc.newOrder(m, name)
		svc.log.Info("order opened", "order", o.ref(), "via", "list")
	}
	svc.setListCutoff(m, o, rl, opened)
	if o.Phrases == nil {
		o.Phrases = map[string]string{}
	}
	for k, v := range phrases {
		o.Phrases[k] = v
	}
	svc.mergeLines(ctx, m, o, lines, len(unknown), true)
	svc.tip(ctx, m, listTip(rl.Lines), o.Restaurant)
}

// listRequests ask to see the running list.
var listRequests = map[string]bool{
	"list": true, "el list": true, "the list": true, "show list": true, "show the list": true,
	"order list": true, "el order": true, "eh el list": true, "list please": true,
}

// handleListRequest posts the running list of each open order again when
// someone asks ("list?"). It reports whether it handled m.
func (svc *Service) handleListRequest(ctx context.Context, m Message) bool {
	if m.ImageID != "" || !listRequests[phraseKey(m.Text)] {
		return false
	}
	open := svc.ordersIn(m.ChatID, isOpen)
	if len(open) == 0 {
		return false
	}
	for _, o := range open {
		svc.showList(ctx, o, true)
		svc.save(o)
	}
	svc.log.Info("list shown on request", "orders", len(open))
	return true
}

// addedLines turns "add" changes into list lines, or nil if any isn't one.
func addedLines(ops []Op) []ItemLine {
	var out []ItemLine
	for _, op := range ops {
		if op.Op != OpAdd || op.Item == "" {
			return nil
		}
		out = append(out, ItemLine{Item: op.Item, Qty: max(op.Qty, 1), Names: op.Names})
	}
	return out
}

// setListCutoff sets o's cutoff from a list's header when the list opened o,
// or when o's initiator sends a clock time. People repost the opening header
// with every update, so "in 10 mins" counts only when it opens the order.
func (svc *Service) setListCutoff(m Message, o *Order, rl rawList, opened bool) {
	if rl.Cutoff == "" || !opened && m.From.ID != o.InitiatorID {
		return
	}
	w, at := parseWhen(rl.Cutoff, svc.now(), svc.loc)
	if !w.OK || !opened && w.In > 0 || at.Equal(o.ClosesAt) {
		return
	}
	o.ClosesAt = at
	svc.log.Info("cutoff set", "order", o.ref(), "closes", at, "via", "header")
}

// mergeLines merges a list into o (see Order.mergeList), and reacts 👍, or 👀
// if it kept other people's lines a full list left out. full is false for
// items someone sent on their own ("2x 3 strips spicy"): lines they leave out
// stay. readByLLM is how many of the lines the LLM read, for the log.
func (svc *Service) mergeLines(ctx context.Context, m Message, o *Order, lines []ItemLine, readByLLM int, full bool) {
	svc.learnOwnNames(m, listNames(lines))
	reaction := ReactOK
	o.MsgIDs = append(o.MsgIDs, m.MsgID)
	if o.mergeList(lines, m.From, svc.resolver(o.ChatID), full) {
		reaction = ReactLook
		svc.reason(m, "I kept lines from other people that your list left out. They can remove their own lines.")
	}
	svc.showOrder(ctx, o)
	svc.save(o)
	svc.log.Info("list applied", "order", o.ref(), "list_lines", len(lines), "read_by_llm", readByLLM,
		"order_lines", len(o.Lines), "kept_others", reaction == ReactLook, "closes", o.ClosesAt)
	svc.react(ctx, m.ChatID, m.MsgID, reaction)
	svc.recheckReceipt(ctx, o)
}
