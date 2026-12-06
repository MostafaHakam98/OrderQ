package api

import (
	"context"
	"strings"
)

// handleList handles a "<Restaurant> order [cutoff]:" list. It opens the order
// if needed and reads known lines itself; only unknown lines go to the LLM.
// forced is the order picked in answer to "which order?" (or nil).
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
	if o != nil && !isOpen(o) {
		svc.fail(ctx, m, alreadyClosed(o))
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

	if o == nil {
		o = svc.newOrder(m, name)
		svc.log.Info("order opened", "order", o.ref(), "via", "list")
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
	svc.mergeLines(ctx, m, o, lines, len(unknown))
}

// mergeLines merges a full list into o (see Order.mergeList), and reacts 👍,
// or 👀 if it kept other people's lines the list left out. readByLLM is how
// many of the lines the LLM read, for the log.
func (svc *Service) mergeLines(ctx context.Context, m Message, o *Order, lines []ItemLine, readByLLM int) {
	svc.learnOwnNames(m, listNames(lines))
	reaction := ReactOK
	if o.mergeList(lines, m.From, svc.resolver(o.ChatID)) {
		reaction = ReactLook
		svc.reason(m, "I kept lines from other people that your list left out. They can remove their own lines.")
	}
	svc.save(o)
	svc.log.Info("list applied", "order", o.ref(), "list_lines", len(lines), "read_by_llm", readByLLM,
		"order_lines", len(o.Lines), "kept_others", reaction == ReactLook, "closes", o.ClosesAt)
	svc.react(ctx, m.ChatID, m.MsgID, reaction)
}
