package bot

import (
	"context"
	"fmt"
	"math/big"
	"strings"
)

// handleImage treats a photo from someone in an order as that order's receipt.
// The order stays the truth for who ordered what; the receipt gives the prices
// and fees, and teaches official item names.
func (b *Bot) handleImage(ctx context.Context, m Message) {
	o := b.receiptOrder(m)
	if o == nil {
		return // not a receipt for any order we know: ignore the photo
	}
	if len(o.Lines) == 0 {
		return
	}
	fetch, ok := b.msg.(ImageFetcher)
	if !ok {
		return
	}
	img, mime, err := fetch.FetchImage(ctx, m.ImageID)
	if err != nil {
		b.log.Error("fetch image", "err", err)
		b.fail(ctx, m, "I couldn't download that photo.")
		return
	}

	lines := o.combined()
	rc := ReceiptContext{Restaurant: o.Restaurant}
	for _, c := range lines {
		rc.OrderLines = append(rc.OrderLines, c.CombinedLine)
	}
	rc.KnownItems, _ = b.st.Items(o.Restaurant)

	stopTyping := b.typing(ctx, m.ChatID)
	r, err := b.llm.ReadReceipt(ctx, rc, img, mime)
	stopTyping()
	if err != nil {
		b.log.Error("read receipt", "err", err)
		b.fail(ctx, m, "I couldn't read the receipt (the language model is unavailable). Send it again in a bit.")
		return
	}
	b.log.Info("receipt", "chat", m.ChatID, "is_receipt", r.IsReceipt, "items", len(r.Items), "matches", len(r.Matches))
	if !r.IsReceipt {
		return
	}

	prices, notes, aliases, err := matchReceipt(lines, r)
	if err != nil {
		b.fail(ctx, m, "The receipt doesn't match the order: "+err.Error()+". You can type the prices instead (\"1 is 85, 2 is 15\", then \"total 612 delivery 25\").")
		return
	}
	if o.Status == StatusOpen {
		b.recordOpenTime(o)
		o.Status = StatusClosed
	}
	o.Prices = prices
	o.Total = piasters(r.Total)
	o.Delivery = 0
	for _, f := range r.Fees {
		if f.Kind == "delivery" || f.Kind == "tip" {
			o.Delivery += piasters(f.Amount)
		}
	}
	o.Notes = notes
	if err := b.postSplit(ctx, o, false); err != nil {
		b.fail(ctx, m, "I couldn't split it: "+err.Error()+".")
		return
	}
	b.learnFromReceipt(o, lines, aliases)
	b.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// receiptOrder finds the order a photo belongs to: the one replied to, else
// the only order (not yet fully paid) that the sender started or ordered in.
func (b *Bot) receiptOrder(m Message) *Order {
	var candidates []*Order
	for _, o := range b.orders {
		if o.ChatID != m.ChatID || o.Status == StatusCancelled {
			continue
		}
		if m.ReplyToMsgID != "" && (o.StartMsgID == m.ReplyToMsgID || o.SummaryMsgID == m.ReplyToMsgID || o.SplitMsgID == m.ReplyToMsgID) {
			return o
		}
		if o.Status == StatusSplit && !owes(o) {
			continue
		}
		if b.inOrder(o, m.From.ID) {
			candidates = append(candidates, o)
		}
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	return nil
}

func (b *Bot) inOrder(o *Order, id string) bool {
	if o.InitiatorID == id {
		return true
	}
	resolve := b.resolver(o.ChatID)
	for _, l := range o.Lines {
		if l.owns(id, resolve) {
			return true
		}
	}
	return false
}

// matchReceipt checks the LLM's matching in code and turns it into unit
// prices per order line. Every order unit must be matched exactly once and
// every receipt unit used exactly once. It also returns substitution notes,
// and the aliases that are safe to learn (order item -> official name, only
// for lines matched to a single receipt item that is the same item).
func matchReceipt(lines []*combinedLine, r Receipt) (map[string]int64, []string, map[string]string, error) {
	if len(r.Items) == 0 || r.Total <= 0 {
		return nil, nil, nil, fmt.Errorf("I couldn't read the items and the total")
	}
	need := make([]int, len(lines))
	used := make([]int, len(r.Items))
	cost := make([]*big.Rat, len(lines))
	official := make([]map[string]bool, len(lines))
	same := make([]bool, len(lines))
	for i := range lines {
		cost[i] = new(big.Rat)
		official[i] = map[string]bool{}
		same[i] = true
	}
	for _, mt := range r.Matches {
		li, ri := mt.OrderLine-1, mt.ReceiptItem-1
		if li < 0 || li >= len(lines) || ri < 0 || ri >= len(r.Items) || mt.Qty <= 0 {
			return nil, nil, nil, fmt.Errorf("the match points at a line that doesn't exist")
		}
		it := r.Items[ri]
		if it.Qty <= 0 {
			return nil, nil, nil, fmt.Errorf("%s has no quantity", it.Official())
		}
		need[li] += mt.Qty
		used[ri] += mt.Qty
		unit := new(big.Rat).Quo(big.NewRat(piasters(it.LinePrice), 1), big.NewRat(int64(it.Qty), 1))
		cost[li].Add(cost[li], new(big.Rat).Mul(unit, big.NewRat(int64(mt.Qty), 1)))
		official[li][it.Official()] = true
		same[li] = same[li] && mt.SameItem
	}
	var problems []string
	for i, c := range lines {
		if need[i] != c.Qty {
			problems = append(problems, fmt.Sprintf("line %d (%s) is %dx in the order but %dx on the receipt", c.N, c.Item, c.Qty, need[i]))
		}
	}
	for i, it := range r.Items {
		if used[i] != it.Qty {
			problems = append(problems, fmt.Sprintf("%dx %s on the receipt isn't in the order", it.Qty-used[i], it.Official()))
		}
	}
	if len(problems) > 0 {
		return nil, nil, nil, fmt.Errorf("%s", strings.Join(problems, "; "))
	}

	prices := map[string]int64{}
	var notes []string
	aliases := map[string]string{}
	for i, c := range lines {
		unit := new(big.Rat).Quo(cost[i], big.NewRat(int64(c.Qty), 1))
		f, _ := unit.Float64()
		prices[c.key] = int64(f + 0.5)
		names := make([]string, 0, len(official[i]))
		for n := range official[i] {
			names = append(names, n)
		}
		switch {
		case !same[i]:
			notes = append(notes, fmt.Sprintf("%s (%s) was charged as %s", c.Item, strings.Join(c.who, "; "), strings.Join(names, " + ")))
		case len(names) == 1:
			aliases[c.key] = names[0]
		}
	}
	return prices, notes, aliases, nil
}

// learnFromReceipt stores official item names and the phrases people used for
// them. Substitutions and lines matched to several different items teach nothing.
func (b *Bot) learnFromReceipt(o *Order, lines []*combinedLine, aliases map[string]string) {
	learned := map[string]string{}
	var items []string
	for _, c := range lines {
		off, ok := aliases[c.key]
		if !ok {
			continue
		}
		items = append(items, off)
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
	if err := b.st.Learn(o.Restaurant, items, learned); err != nil {
		b.log.Error("learn from receipt", "err", err)
	}
}
