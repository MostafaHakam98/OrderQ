package api

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Resolver says which account a written name belongs to ("" if unknown).
type resolver func(name string) string

func namesKey(names []NameQty) string {
	ks := make([]string, len(names))
	for i, n := range names {
		ks[i] = norm(n.Name)
	}
	sort.Strings(ks)
	return strings.Join(ks, ",")
}

func lineKey(item string, names []NameQty) string { return norm(item) + "|" + namesKey(names) }

func (l *Line) key() string { return lineKey(l.Item, l.Names) }

// ownerLine says whether o has a line of item that someone sent for
// themselves (no written names) and name is that person.
func (o *Order) ownerLine(item, name string, resolve resolver) bool {
	for _, l := range o.Lines {
		if len(l.Names) == 0 && norm(l.Item) == norm(item) &&
			(resolve(name) == l.OwnerID || sameName(name, l.OwnerName, resolve)) {
			return true
		}
	}
	return false
}

// owns says whether account id owns (or added) the line.
func (l *Line) owns(id string, resolve resolver) bool {
	if l.AddedBy == id || l.OwnerID == id {
		return true
	}
	for _, n := range l.Names {
		if resolve(n.Name) == id {
			return true
		}
	}
	return false
}

func (l *Line) who() string {
	if len(l.Names) == 0 {
		return l.OwnerName
	}
	parts := make([]string, len(l.Names))
	for i, n := range l.Names {
		parts[i] = n.Name
		if n.Qty > 0 && (len(l.Names) > 1 || n.Qty != l.Qty) { // "Omar", not "Omar 1"
			parts[i] = fmt.Sprintf("%s %d", n.Name, n.Qty)
		}
	}
	return strings.Join(parts, ", ")
}

func (o *Order) removeLine(l *Line) {
	for i, x := range o.Lines {
		if x == l {
			o.Lines = append(o.Lines[:i], o.Lines[i+1:]...)
			return
		}
	}
}

func (o *Order) noteEdit(l *Line, from, to int, by Member, resolve resolver) {
	if l.owns(by.ID, resolve) {
		return
	}
	o.Edits = append(o.Edits, fmt.Sprintf("%s %d→%d (by %s)", l.Item, from, to, by.Name))
}

// mergeList merges a reposted full list into the order.
//
// Lines are matched by item + written names. A changed quantity is applied
// (and noted if the line belongs to someone else). New lines are added; lines
// without names belong to the poster. A line missing from the repost is
// removed only if it belongs to the poster; otherwise it is kept and kept=true.
// Unless full, missing lines are left alone: lines someone sent on their own.
func (o *Order) mergeList(lines []ItemLine, by Member, resolve resolver, full bool) (kept bool) {
	type want struct {
		item  string
		qty   int
		names []NameQty
	}
	wants := map[string]*want{}
	var order []string
	for _, il := range lines {
		item := clean(il.Item)
		if item == "" {
			continue
		}
		qty := il.Qty
		if qty <= 0 {
			qty = 1
		}
		names := cleanNames(il.Names)
		if len(names) == 1 && o.ownerLine(item, names[0].Name, resolve) {
			// "(Ali Hakam)" in a copy of the bot's list is the line Ali
			// sent for himself, which has an owner and no written names.
			names = nil
		}
		k := lineKey(item, names)
		if w, ok := wants[k]; ok {
			w.qty += qty
			continue
		}
		wants[k] = &want{item, qty, names}
		order = append(order, k)
	}

	groups := map[string][]*Line{}
	for _, l := range o.Lines {
		groups[l.key()] = append(groups[l.key()], l)
	}

	// A line whose names changed ("(Hakam, Ouf)" -> "(Hakam, Ouf, heba)") is the
	// same line edited, not a new one: same item, overlapping names, and the
	// old version is missing from the repost. Only a full list says what's missing.
	for _, k := range order {
		w := wants[k]
		if len(groups[k]) > 0 || len(w.names) == 0 || !full {
			continue
		}
		for ok, g := range groups {
			if _, still := wants[ok]; still || len(g) != 1 {
				continue
			}
			l := g[0]
			if norm(l.Item) != norm(w.item) || !namesOverlap(l.Names, w.names, resolve) {
				continue
			}
			from := l.Qty
			l.Names, l.Qty = w.names, w.qty
			if from != w.qty {
				o.noteEdit(l, from, w.qty, by, resolve)
			}
			delete(groups, ok)
			groups[k] = g
			wants[k].qty = l.Qty
			break
		}
	}

	for _, k := range order {
		w := wants[k]
		group := groups[k]
		if len(group) == 0 {
			o.Lines = append(o.Lines, newLine(w.item, w.qty, w.names, by))
			continue
		}
		have := 0
		for _, l := range group {
			have += l.Qty
		}
		// Explicit per-name counts may change without the total changing.
		if len(w.names) > 0 {
			group[0].Names = w.names
		}
		if delta := w.qty - have; delta != 0 {
			target := group[0]
			for _, l := range group {
				if l.owns(by.ID, resolve) {
					target = l
					break
				}
			}
			from := target.Qty
			target.Qty += delta
			o.noteEdit(target, from, max(target.Qty, 0), by, resolve)
			if target.Qty <= 0 {
				o.removeLine(target)
			}
		}
	}

	for k, group := range groups {
		if _, ok := wants[k]; ok || !full {
			continue
		}
		for _, l := range group {
			if l.owns(by.ID, resolve) {
				o.removeLine(l)
			} else {
				kept = true
			}
		}
	}
	return kept
}

// applyOps applies free-text changes, all or none: it returns false, with o
// unchanged, if one of them can't be applied.
func (o *Order) applyOps(ops []Op, by Member, resolve resolver) bool {
	trial := &Order{Lines: make([]*Line, len(o.Lines)), Edits: slices.Clip(o.Edits)}
	for i, l := range o.Lines {
		c := *l
		trial.Lines[i] = &c
	}
	if !trial.tryOps(ops, by, resolve) {
		return false
	}
	o.Lines, o.Edits = trial.Lines, trial.Edits
	return true
}

func (o *Order) tryOps(ops []Op, by Member, resolve resolver) bool {
	for _, op := range ops {
		item := clean(op.Item)
		if item == "" {
			return false
		}
		names := cleanNames(op.Names)
		switch op.Op {
		case OpAdd:
			qty := max(op.Qty, 1)
			l := o.ownLine(item, names, by.ID)
			if l == nil {
				o.Lines = append(o.Lines, newLine(item, qty, names, by))
				continue
			}
			from := l.Qty
			l.Qty += qty
			o.noteEdit(l, from, l.Qty, by, resolve)
		case OpRemove, OpSetQty:
			l := o.findLine(item, names, by.ID)
			if l == nil {
				return false
			}
			from := l.Qty
			switch {
			case op.Op == OpSetQty:
				l.Qty = op.Qty
			case op.Qty > 0 && op.Qty < l.Qty:
				l.Qty -= op.Qty
			default:
				l.Qty = 0
			}
			o.noteEdit(l, from, l.Qty, by, resolve)
			if l.Qty <= 0 {
				o.removeLine(l)
			}
		default:
			return false
		}
	}
	return true
}

// ownLine finds the line an "add" goes to: the same item for the same names,
// or, without names, the sender's own line with that item.
func (o *Order) ownLine(item string, names []NameQty, sender string) *Line {
	k := lineKey(item, names)
	for _, l := range o.Lines {
		if l.key() == k && (len(names) > 0 || l.OwnerID == sender) {
			return l
		}
	}
	return nil
}

// findLine finds the line a "remove"/"set_qty" refers to: the sender's own
// line (or the one with those names) first, else the only line with that item.
func (o *Order) findLine(item string, names []NameQty, sender string) *Line {
	if l := o.ownLine(item, names, sender); l != nil {
		return l
	}
	var match *Line
	for _, l := range o.Lines {
		if norm(l.Item) == norm(item) {
			if match != nil {
				return nil // ambiguous
			}
			match = l
		}
	}
	return match
}

func newLine(item string, qty int, names []NameQty, by Member) *Line {
	l := &Line{Item: item, Qty: qty, Names: names, AddedBy: by.ID, Original: item}
	if len(names) == 0 {
		l.OwnerID, l.OwnerName = by.ID, by.Name
	}
	return l
}

func namesOverlap(a, b []NameQty, resolve resolver) bool {
	for _, x := range a {
		for _, y := range b {
			if sameName(x.Name, y.Name, resolve) {
				return true
			}
		}
	}
	return false
}

// sameName says whether two written names are the same person: equal, or one
// a typo of the other ("Marevn", "Marven"): one letter off (two for long
// names), unless they are two different people the bot knows (Hazem, Hatem).
func sameName(a, b string, resolve resolver) bool {
	a, b = norm(a), norm(b)
	if a == b {
		return true
	}
	n := min(len([]rune(a)), len([]rune(b)))
	limit := 0
	switch {
	case n >= 7:
		limit = 2
	case n >= 4:
		limit = 1
	}
	if limit == 0 || typoDistance(a, b) > limit {
		return false
	}
	ia, ib := resolve(a), resolve(b)
	return ia == "" || ib == "" || ia == ib
}

func cleanNames(in []NameQty) []NameQty {
	var out []NameQty
	for _, n := range in {
		if name := clean(n.Name); name != "" {
			out = append(out, NameQty{Name: name, Qty: max(n.Qty, 0)})
		}
	}
	return out
}

// combined adds up lines with the same item, numbered from 1 in order of first appearance.
type combinedLine struct {
	CombinedLine
	key   string
	who   []string
	lines []*Line
}

func (o *Order) combined() []*combinedLine {
	var out []*combinedLine
	byKey := map[string]*combinedLine{}
	for _, l := range o.Lines {
		k := norm(l.Item)
		c, ok := byKey[k]
		if !ok {
			c = &combinedLine{CombinedLine: CombinedLine{N: len(out) + 1, Item: l.Item}, key: k}
			byKey[k] = c
			out = append(out, c)
		}
		c.Qty += l.Qty
		c.lines = append(c.lines, l)
		c.who = append(c.who, l.who())
		for _, n := range l.Names {
			c.Names = append(c.Names, n.Name)
		}
	}
	return out
}

// line is combined line n (from 1), or nil.
func (o *Order) line(n int) *combinedLine {
	lines := o.combined()
	if n < 1 || n > len(lines) {
		return nil
	}
	return lines[n-1]
}

// rename renames combined line n, keeping its price. It returns false if
// there is no line n or no new name.
func (o *Order) rename(n int, to string) bool {
	c, to := o.line(n), clean(to)
	if c == nil || to == "" {
		return false
	}
	for _, l := range c.lines {
		l.Item = to
	}
	if p, ok := o.Prices[c.key]; ok {
		delete(o.Prices, c.key)
		o.Prices[norm(to)] = p
	}
	return true
}

// merge makes combined line fromN the same item as line intoN. It returns
// false unless both lines exist and differ.
func (o *Order) merge(fromN, intoN int) bool {
	from, into := o.line(fromN), o.line(intoN)
	if from == nil || into == nil || from == into {
		return false
	}
	for _, l := range from.lines {
		l.Item = into.Item
	}
	delete(o.Prices, from.key)
	return true
}

// missingPrices are the numbers of the combined lines without a price.
func (o *Order) missingPrices() []int {
	var out []int
	for _, c := range o.combined() {
		if _, ok := o.Prices[c.key]; !ok {
			out = append(out, c.N)
		}
	}
	return out
}
