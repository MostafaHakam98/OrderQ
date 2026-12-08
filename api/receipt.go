package api

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"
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
		switch {
		case len(candidates) <= 1:
			svc.log.Debug("photo ignored: sender is in no active order")
		case svc.isReceipt(ctx, m):
			// Read again once an order is picked: matching needs its lines.
			svc.askWhichOrder(ctx, m, "photo", candidates, func(ctx context.Context, o *Order) { svc.handleImage(ctx, m, o) })
		}
		return // otherwise not a receipt for any order we know: ignore the photo
	}
	if len(o.Lines) == 0 {
		svc.log.Debug("photo ignored: order is empty", "order", o.ref())
		return
	}
	img, mime, err := svc.msg.FetchImage(ctx, m.ImageID)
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

	var r Receipt
	took, err := svc.think(ctx, m.ChatID, func() (err error) {
		r, err = svc.llm.ReadReceipt(ctx, rc, img, mime)
		return err
	})
	if err != nil {
		svc.log.Error("llm: read receipt failed", "order", o.ref(), "took", took, "impact", "receipt not read, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't read the receipt (the language model is unavailable). Send it again in a bit.")
		return
	}
	svc.log.Info("receipt read", "order", o.ref(), "is_receipt", r.IsReceipt, "items", len(r.Items), "candidates", len(r.Candidates), "took", took)
	if !r.IsReceipt {
		return
	}
	if r.OtherRestaurant {
		svc.log.Info("receipt from another restaurant, ignored", "order", o.ref())
		return
	}
	if p := m.payee; p != nil && p.ID != o.InitiatorID {
		svc.log.Info("initiator changed: receipt came with their payment link", "order", o.ref(), "from", o.InitiatorID, "to", p.ID)
		o.InitiatorID, o.InitiatorName = p.ID, p.Name
		svc.save(o)
	}
	svc.applyReceipt(ctx, m, o, r, lines, false)
}

// applyReceipt prices o from r and posts the split, or says what doesn't
// match and keeps r for a fix. m is the receipt's message. fixing is set when
// people are fixing the order by replies: receipt items nobody wrote are then
// left for them to say whose, not put on the initiator.
func (svc *Service) applyReceipt(ctx context.Context, m Message, o *Order, r Receipt, lines []*combinedLine, fixing bool) {
	prices, notes, official, err := matchReceipt(lines, r)
	if left := unlisted(lines, r); err != nil && left != nil && !fixing {
		// Everything in the chat is on the receipt, plus things the person
		// ordering got without writing them: those are theirs.
		before, unlistedBefore := slices.Clone(o.Lines), o.Unlisted
		var r2 Receipt
		var lines2 []*combinedLine
		lines2, r2 = o.addUnlisted(r, left)
		if prices, notes, official, err = matchReceipt(lines2, r2); err != nil {
			o.Lines, o.Unlisted = before, unlistedBefore
		} else {
			lines = lines2
			svc.log.Info("receipt items not in the chat put on the initiator", "order", o.ref(), "items", len(o.Unlisted))
		}
	}
	if err != nil {
		// Said out loud, not only as 🤔: the photo may be far up the chat, and
		// people need to know the receipt wasn't used.
		svc.log.Warn("receipt doesn't match order", "order", o.ref(), "order_lines", len(lines), "receipt_items", len(r.Items), "err", err)
		var mm *receiptMismatch
		if errors.As(err, &mm) {
			svc.receiptMismatched(ctx, m, o, r, lines, mm)
			return
		}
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
		if f.Kind == FeeDelivery || f.Kind == FeeTip {
			o.Delivery += piasters(f.Amount)
		}
	}
	o.Notes = notes
	if err := svc.postSplit(ctx, o); err != nil {
		svc.failLoud(ctx, m, fmt.Sprintf("I couldn't split the %s order (%s): %s.", o.Restaurant, o.InitiatorName, err.Error()))
		return
	}
	svc.learnFromReceipt(o, lines, official)
	svc.log.Info("receipt applied", "order", o.ref(), "notes", len(notes), "items_learned", len(official))
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
}

// isReceipt reads m's photo with no order, so "which order?" is only asked
// about receipts: any other photo is ignored without a word.
func (svc *Service) isReceipt(ctx context.Context, m Message) bool {
	img, mime, err := svc.msg.FetchImage(ctx, m.ImageID)
	if err != nil {
		svc.log.Error("fetch photo failed", "impact", "receipt not read, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't download that photo.")
		return false
	}
	started := time.Now()
	r, err := svc.llm.ReadReceipt(ctx, ReceiptContext{}, img, mime)
	took := time.Since(started).Round(100 * time.Millisecond)
	if err != nil {
		svc.log.Error("llm: read receipt failed", "took", took, "impact", "receipt not read, sender saw 🤔", "err", err)
		svc.fail(ctx, m, "I couldn't read the receipt (the language model is unavailable). Send it again in a bit.")
		return false
	}
	svc.log.Info("photo read before asking which order", "is_receipt", r.IsReceipt, "took", took)
	return r.IsReceipt
}

// receiptOrder finds the open or closed order a photo belongs to: the one
// replied to, else the only one the sender started or ordered in.
// If there are several, it returns them instead.
func (svc *Service) receiptOrder(m Message) (*Order, []*Order) {
	active := svc.active(m.ChatID) // open or closed: a split one only waits for payments
	if o := byReply(m, active); o != nil {
		return o, nil
	}
	candidates := filter(active, func(o *Order) bool { return svc.inOrder(o, m.From.ID) })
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

// receiptFlow matches order units to receipt units: same items first, then
// substitutions.
func receiptFlow(lines []*combinedLine, r Receipt) (*flow, error) {
	if len(r.Items) == 0 || r.Total <= 0 {
		return nil, fmt.Errorf("I couldn't read the items and the total")
	}
	need := make([]int, len(lines))
	for i, c := range lines {
		need[i] = c.Qty
	}
	have := make([]int, len(r.Items))
	for j, it := range r.Items {
		if it.Qty <= 0 {
			return nil, fmt.Errorf("%s has no quantity", it.Official())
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
	return f, nil
}

// unlisted is how many units of each receipt item are left over when every
// order line was found on the receipt: what the person ordering added without
// writing it in the chat. It is nil if an order line is missing from the
// receipt, or nothing is left over.
func unlisted(lines []*combinedLine, r Receipt) []int {
	f, err := receiptFlow(lines, r)
	if err != nil {
		return nil
	}
	for i, c := range lines {
		if f.matched(i) != c.Qty {
			return nil
		}
	}
	left, any := make([]int, len(r.Items)), false
	for j, it := range r.Items {
		left[j] = it.Qty - f.used(j)
		any = any || left[j] > 0
	}
	if !any {
		return nil
	}
	return left
}

// addUnlisted puts the left-over receipt items on o's initiator, as lines
// matched to those items, and returns o's new lines and the receipt with
// the matching candidates. It records them in o.Unlisted for the split.
func (o *Order) addUnlisted(r Receipt, left []int) ([]*combinedLine, Receipt) {
	initiator := Member{ID: o.InitiatorID, Name: o.InitiatorName}
	o.Unlisted = nil
	var added []string
	for j, n := range left {
		if n > 0 {
			name := r.Items[j].Official()
			o.Lines = append(o.Lines, newLine(name, n, nil, initiator))
			o.Unlisted = append(o.Unlisted, fmt.Sprintf("%dx %s", n, name))
			added = append(added, norm(name))
		}
	}
	lines := o.combined()
	r.Candidates = slices.Clone(r.Candidates)
	for j, n := range left {
		if n == 0 {
			continue
		}
		for _, c := range lines {
			if c.key == norm(r.Items[j].Official()) {
				r.Candidates = append(r.Candidates, Candidate{OrderLine: c.N, ReceiptItem: j + 1, SameItem: true})
			}
		}
	}
	return lines, r
}

// matchReceipt assigns receipt units to order units: every order unit to
// exactly one receipt unit, every receipt unit used once. Same-item
// candidates are used first; substitutions only for what is left. It returns
// unit prices per order line, substitution notes, and the official name of
// each line matched entirely to one same receipt item (safe to learn).
func matchReceipt(lines []*combinedLine, r Receipt) (PriceMap, []string, map[string]string, error) {
	f, err := receiptFlow(lines, r)
	if err != nil {
		return nil, nil, nil, err
	}

	mm := &receiptMismatch{}
	for i, c := range lines {
		if got := f.matched(i); got != c.Qty {
			mm.short = append(mm.short, shortLine{c, got})
		}
	}
	for j, it := range r.Items {
		if left := it.Qty - f.used(j); left > 0 {
			mm.extra = append(mm.extra, fmt.Sprintf("%dx %s", left, it.Official()))
		}
	}
	if len(mm.short) > 0 || len(mm.extra) > 0 {
		return nil, nil, nil, mm
	}

	prices := PriceMap{}
	var notes []string
	official := map[string]string{}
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
			official[c.key] = list[0]
		}
	}
	return prices, notes, official, nil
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
