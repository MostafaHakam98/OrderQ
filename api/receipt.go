package api

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// handleImage treats a photo from someone in an order as that order's receipt.
// The order stays the truth for who ordered what; the receipt gives the prices
// and fees, and teaches official item names.
// forced is the order picked in answer to "which order?" (or nil).
func (svc *Service) handleImage(ctx context.Context, m Message, forced *Order) {
	o, candidates := forced, []*Order(nil)
	if o == nil {
		o, candidates = svc.receiptOrder(m)
	}
	if o == nil {
		if len(candidates) > 1 {
			svc.askWhichOrder(ctx, &pendingChoice{msg: m, kind: "photo", orders: candidates})
		} else {
			svc.log.Debug("photo ignored: sender is in no active order")
		}
		return // otherwise not a receipt for any order we know: ignore the photo
	}
	if len(o.Lines) == 0 {
		svc.log.Debug("photo ignored: order is empty", "order", o.ref())
		return
	}
	fetch, ok := svc.msg.(ImageFetcher)
	if !ok {
		return
	}
	img, mime, err := fetch.FetchImage(ctx, m.ImageID)
	if err != nil {
		svc.log.Error("fetch photo failed", "order", o.ref(), "impact", "receipt not read, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't download that photo.")
		return
	}

	lines := o.combined()
	rc := ReceiptContext{Restaurant: o.Restaurant}
	for _, c := range lines {
		rc.OrderLines = append(rc.OrderLines, c.CombinedLine)
	}
	rc.KnownItems = svc.menu(o.Restaurant).items

	stopTyping := svc.typing(ctx, m.ChatID)
	r, err := svc.llm.ReadReceipt(ctx, rc, img, mime)
	stopTyping()
	if err != nil {
		svc.log.Error("llm: read receipt failed", "order", o.ref(), "impact", "receipt not read, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't read the receipt (the language model is unavailable). Send it again in a bit.")
		return
	}
	svc.log.Info("receipt read", "order", o.ref(), "is_receipt", r.IsReceipt, "items", len(r.Items), "candidates", len(r.Candidates))
	if !r.IsReceipt {
		return
	}

	prices, notes, aliases, err := matchReceipt(lines, r)
	if err != nil {
		// Said out loud, not only as 🤔: the photo may be far up the chat, and
		// people need to know the receipt wasn't used.
		svc.log.Warn("receipt doesn't match order", "order", o.ref(), "order_lines", len(lines), "receipt_items", len(r.Items), "err", err)
		svc.failLoud(ctx, m, fmt.Sprintf("That receipt doesn't match the %s order (%s): %s. Nothing was priced. %s can type the prices instead (\"1 is 85, 2 is 15\", then \"total 612 delivery 25\").",
			o.Restaurant, o.InitiatorName, err.Error(), o.InitiatorName))
		return
	}
	if o.Status == StatusOpen {
		o.Status = StatusClosed
		o.ClosedAt = svc.now()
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
	if err := svc.postSplit(ctx, o, false); err != nil {
		svc.failLoud(ctx, m, fmt.Sprintf("I couldn't split the %s order (%s): %s.", o.Restaurant, o.InitiatorName, err.Error()))
		return
	}
	svc.learnFromReceipt(o, lines, aliases)
	svc.log.Info("receipt applied", "order", o.ref(), "notes", len(notes), "aliases_learned", len(aliases))
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// receiptOrder finds the open or closed order a photo belongs to: the one
// replied to, else the only one the sender started or ordered in.
// If there are several, it returns them instead.
func (svc *Service) receiptOrder(m Message) (*Order, []*Order) {
	var candidates []*Order
	for _, o := range svc.active(m.ChatID) { // open or closed: a split one only waits for payments
		if m.ReplyToMsgID != "" && (o.StartMsgID == m.ReplyToMsgID || o.SummaryMsgID == m.ReplyToMsgID) {
			return o, nil
		}
		if svc.inOrder(o, m.From.ID) {
			candidates = append(candidates, o)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	return nil, candidates
}

func (svc *Service) inOrder(o *Order, id string) bool {
	if o.InitiatorID == id {
		return true
	}
	resolve := svc.resolver(o.ChatID)
	for _, l := range o.Lines {
		if l.owns(id, resolve) {
			return true
		}
	}
	return false
}

// matchReceipt assigns receipt units to order units: every order unit to
// exactly one receipt unit, every receipt unit used once. Same-item
// candidates are used first; substitutions only for what is left. It returns
// unit prices per order line, substitution notes, and the aliases that are
// safe to learn (lines matched entirely to one same receipt item).
func matchReceipt(lines []*combinedLine, r Receipt) (PriceMap, []string, map[string]string, error) {
	if len(r.Items) == 0 || r.Total <= 0 {
		return nil, nil, nil, fmt.Errorf("I couldn't read the items and the total")
	}
	need := make([]int, len(lines))
	for i, c := range lines {
		need[i] = c.Qty
	}
	have := make([]int, len(r.Items))
	for j, it := range r.Items {
		if it.Qty <= 0 {
			return nil, nil, nil, fmt.Errorf("%s has no quantity", it.Official())
		}
		have[j] = it.Qty
	}
	f := newFlow(need, have)
	for _, pass := range []bool{true, false} { // exact matches first, then substitutions
		for _, c := range r.Candidates {
			li, ri := c.OrderLine-1, c.ReceiptItem-1
			if li < 0 || li >= len(lines) || ri < 0 || ri >= len(r.Items) {
				continue
			}
			if c.SameItem == pass {
				f.allow(li, ri, pass)
			}
		}
		f.run()
	}

	var problems []string
	for i, c := range lines {
		if got := f.matched(i); got != c.Qty {
			problems = append(problems, fmt.Sprintf("line %d (%s) is %dx in the order but I found %dx on the receipt", c.N, c.Item, c.Qty, got))
		}
	}
	for j, it := range r.Items {
		if left := it.Qty - f.used(j); left > 0 {
			problems = append(problems, fmt.Sprintf("%dx %s on the receipt isn't in the order", left, it.Official()))
		}
	}
	if len(problems) > 0 {
		return nil, nil, nil, fmt.Errorf("%s", strings.Join(problems, "; "))
	}

	prices := PriceMap{}
	var notes []string
	aliases := map[string]string{}
	for i, c := range lines {
		cost := new(big.Rat)
		names := map[string]bool{}
		same := true
		for j, it := range r.Items {
			q := f.units(i, j)
			if q == 0 {
				continue
			}
			unit := new(big.Rat).Quo(big.NewRat(piasters(it.LinePrice), 1), big.NewRat(int64(it.Qty), 1))
			cost.Add(cost, new(big.Rat).Mul(unit, big.NewRat(int64(q), 1)))
			names[it.Official()] = true
			same = same && f.exact(i, j)
		}
		prices[c.key] = cost.Quo(cost, big.NewRat(int64(c.Qty), 1))
		var list []string
		for n := range names {
			list = append(list, n)
		}
		sort.Strings(list)
		switch {
		case !same:
			notes = append(notes, fmt.Sprintf("%s (%s) was charged as %s", c.Item, strings.Join(c.who, "; "), strings.Join(list, " + ")))
		case len(list) == 1:
			aliases[c.key] = list[0]
		}
	}
	return prices, notes, aliases, nil
}

// flow is a tiny max-flow (Edmonds–Karp) from order lines to receipt items.
type flow struct {
	n, src, dst int
	capacity    [][]int
	isExact     [][]bool
	lines       int
}

func newFlow(need, have []int) *flow {
	n := len(need) + len(have) + 2
	f := &flow{n: n, src: n - 2, dst: n - 1, lines: len(need)}
	f.capacity = make([][]int, n)
	f.isExact = make([][]bool, n)
	for i := range f.capacity {
		f.capacity[i] = make([]int, n)
		f.isExact[i] = make([]bool, n)
	}
	for i, q := range need {
		f.capacity[f.src][i] = q
	}
	for j, q := range have {
		f.capacity[f.lines+j][f.dst] = q
	}
	return f
}

const unlimited = 1 << 30

func (f *flow) allow(line, item int, exact bool) {
	u, v := line, f.lines+item
	if f.capacity[u][v] == 0 && f.capacity[v][u] == 0 {
		f.capacity[u][v] = unlimited
		f.isExact[u][v] = exact
	}
}

func (f *flow) run() {
	for {
		prev := make([]int, f.n)
		for i := range prev {
			prev[i] = -1
		}
		prev[f.src] = f.src
		queue := []int{f.src}
		for len(queue) > 0 && prev[f.dst] < 0 {
			u := queue[0]
			queue = queue[1:]
			for v := 0; v < f.n; v++ {
				if prev[v] < 0 && f.capacity[u][v] > 0 {
					prev[v] = u
					queue = append(queue, v)
				}
			}
		}
		if prev[f.dst] < 0 {
			return
		}
		push := unlimited
		for v := f.dst; v != f.src; v = prev[v] {
			push = min(push, f.capacity[prev[v]][v])
		}
		for v := f.dst; v != f.src; v = prev[v] {
			f.capacity[prev[v]][v] -= push
			f.capacity[v][prev[v]] += push
		}
	}
}

// units is how many units of order line i went to receipt item j.
func (f *flow) units(i, j int) int {
	v := f.lines + j
	if f.capacity[i][v] == 0 && f.capacity[v][i] == 0 {
		return 0
	}
	return f.capacity[v][i] // the reverse capacity is the flow sent
}

func (f *flow) exact(i, j int) bool { return f.isExact[i][f.lines+j] }

func (f *flow) matched(i int) int {
	n := 0
	for j := 0; f.lines+j < f.src; j++ {
		n += f.units(i, j)
	}
	return n
}

func (f *flow) used(j int) int {
	n := 0
	for i := 0; i < f.lines; i++ {
		n += f.units(i, j)
	}
	return n
}

// learnFromReceipt stores official item names and the phrases people used for
// them. Substitutions and lines matched to several different items teach nothing.
func (svc *Service) learnFromReceipt(o *Order, lines []*combinedLine, aliases map[string]string) {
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
	if err := svc.st.Learn(o.Restaurant, items, learned); err != nil {
		svc.log.Error("store: learn from receipt failed", "order", o.ref(), "impact", "official names not remembered", "err", err)
	}
}
