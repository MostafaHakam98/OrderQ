package api

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// This file reads order lists without the LLM. Anything it isn't sure about
// is left for the LLM.

// cutoffWords introduce a list's cutoff time; clock is the time itself.
const (
	cutoffWords = `(?:cut+\s*-?\s*off|by|till|until)`
	clock       = `(\d{1,2})[:.](\d{2})`
)

var (
	headerRe  = regexp.MustCompile(`(?i)^(.+?)\s+order\b(.*)$`)                         // "Costa Order Cuttoff 9:20:"
	headerRe2 = regexp.MustCompile(`(?i)^order(?:ing)?\s+(?:(?:from|men|mn)\s+)?(.+)$`) // "Order Baraka:", "Ordering abo youness in 10 mins"
	// mentionRe is a mention ("@Qcrumb", "@201001234567"), not the "@" in an
	// address like name@instapay.
	mentionRe = regexp.MustCompile(`(?:^|\s)@\S+`)
	// timeStartRe finds where a time starts in a header, after the restaurant.
	timeStartRe = regexp.MustCompile(`(?i)\s*(?:\(|\b(?:` + cutoffWords + `|at|in\s+(?:\d+|an?|half|nos|one))\b|\b\d{1,2}(?:[:.]\d{2}|\s*[ap]\.?m\b)).*$`)
	inMinRe     = regexp.MustCompile(`(?i)\bin\s+(\d{1,3})\s*(?:mins?|minutes?|m)\b`)
	ampmRe      = regexp.MustCompile(`(?i)\b(\d{1,2})(?:[:.](\d{2}))?\s*([ap])\.?m\b`)
	clockRe     = regexp.MustCompile(clock)
	// bareClockRe is an hour alone, right after a cutoff word ("cutoff 2").
	bareClockRe = regexp.MustCompile(`(?i)` + cutoffWords + `\s*:?\s*(?:at\s+)?(\d{1,2})\s*$`)
	qtyRe       = regexp.MustCompile(`(?i)^(\d{1,3})\s*[x×*]\s*(.*)$`)
	// namedRe is a line ending with names in brackets: "chicken breast (yasser)".
	namedRe   = regexp.MustCompile(`\([^()]*(?:\([^()]*\)[^()]*)*\)[\s.,;:]*$`)
	namesRe   = regexp.MustCompile(`^(.*?)\s*\(([^()]*)\)[\s.,;:]*$`)
	nameQty   = regexp.MustCompile(`^(.*?)\s+(\d{1,3})$`)
	nameSepRe = regexp.MustCompile(`\s*(?:,|&|\band\b|،)\s*`)
)

// when is a cutoff as written: a clock time, or minutes from now.
type when struct {
	Hour, Min int
	AMPM      bool // Hour is 0-23 as written with am/pm, not either half of the day
	In        int  // minutes from now ("in 10 mins"); 0 = use Hour:Min
	OK        bool
}

// at is the time w means, written at now.
func (w when) at(now time.Time, loc *time.Location) time.Time {
	if w.In > 0 {
		return now.Add(time.Duration(w.In) * time.Minute)
	}
	if w.AMPM {
		return nextAt(now, loc, []int{w.Hour}, w.Min)
	}
	return cutoffTime(now, loc, w.Hour, w.Min)
}

// parseWhen reads a cutoff from s: "9:20", "2pm", "1:30 pm", "in 10 mins",
// or an hour alone after a cutoff word ("cutoff 2"). With both a clock time
// and minutes from now ("in 10 mins (1 pm)"), the later one wins.
func parseWhen(s string, now time.Time, loc *time.Location) (when, time.Time) {
	var ws []when
	if m := inMinRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n > 0 {
			ws = append(ws, when{In: n, OK: true})
		}
	}
	if m := ampmRe.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		if h >= 1 && h <= 12 && mi < 60 {
			if strings.EqualFold(m[3], "p") && h < 12 {
				h += 12
			}
			if strings.EqualFold(m[3], "a") && h == 12 {
				h = 0
			}
			ws = append(ws, when{Hour: h, Min: mi, AMPM: true, OK: true})
		}
	} else if h, mi, ok := parseClock(s); ok {
		ws = append(ws, when{Hour: h, Min: mi, OK: true})
	} else if m := bareClockRe.FindStringSubmatch(s); m != nil {
		if h, _ := strconv.Atoi(m[1]); h >= 1 && h <= 23 {
			ws = append(ws, when{Hour: h, OK: true})
		}
	}
	var best when
	var bestAt time.Time
	for _, w := range ws {
		if t := w.at(now, loc); bestAt.IsZero() || t.After(bestAt) {
			best, bestAt = w, t
		}
	}
	return best, bestAt
}

// rawList is a message shaped like a header ("<Restaurant> order [cutoff 9:20]:",
// "Order from <Restaurant>", "Ordering <Restaurant> in 10 mins", or just the
// restaurant's name) and item lines. A header alone ("Order sultan ayoub
// cutoff 2:30") is a list with no lines: it only opens the order.
type rawList struct {
	Restaurant string
	Cutoff     string // the header's text after the restaurant, read with parseWhen
	Lines      []string
	BareName   bool // the header is only a name ("Gad"), not "... order"
}

// headerStop are words that, as a whole header, are not a restaurant.
var headerStop = map[string]bool{
	"now": true, "done": true, "it": true, "this": true, "that": true, "please": true, "pls": true, "plz": true,
	"again": true, "kaman": true, "tany": true, "tani": true, "soon": true, "later": true, "yalla": true,
	"wait": true, "update": true, "updated": true, "final": true, "list": true, "edit": true, "edited": true,
	"new": true, "total": true, "menu": true, "ok": true, "okay": true, "sorry": true, "correction": true,
	"fixed": true, "ana": true, "me": true, "us": true, "anyone": true, "guys": true, "shabab": true,
}

// restaurantName checks a header's restaurant: short, with a letter, and
// not just filler words ("ordering now").
func restaurantName(s string) (string, bool) {
	s = strings.Trim(clean(s), " -:*•")
	f := strings.Fields(phraseKey(s))
	if len(f) == 0 || len(f) > 4 || !strings.ContainsFunc(s, unicode.IsLetter) {
		return "", false
	}
	for _, w := range f {
		if !headerStop[w] {
			return s, true
		}
	}
	return "", false
}

// isItemLine is true for a line that looks like an order item: a bullet, a
// quantity ("2x", "2*"), or names in brackets at the end.
func isItemLine(l string) bool {
	r, _ := utf8.DecodeRuneInString(l)
	return strings.ContainsRune("-•*·–—", r) || qtyRe.MatchString(l) || namedRe.MatchString(l)
}

// parseList recognizes a list by its header. The header must name a short
// restaurant and most following lines must look like items. A header that is
// only a name needs every line to look like an item, and a header alone must
// start with "order".
func parseList(text string) (rawList, bool) {
	var rl rawList
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = clean(l); l != "" && l != listFooter {
			lines = append(lines, l)
		}
	}
	// The bot is often mentioned on a list's header ("@Qcrumb order Abo
	// Younes 1:10"): mentions aren't the restaurant, and a line of only
	// mentions isn't the header. A mention with one line ("@Qcrumb order
	// from Lamada") is left to the model.
	if len(lines) > 1 {
		if lines[0] = clean(mentionRe.ReplaceAllString(lines[0], " ")); lines[0] == "" {
			lines = lines[1:]
		}
	}
	if len(lines) == 0 {
		return rl, false
	}
	head := strings.TrimRight(lines[0], " :")
	var name string
	switch m := headerRe2.FindStringSubmatch(head); {
	case m != nil:
		name = m[1]
		if loc := timeStartRe.FindStringIndex(name); loc != nil {
			name, rl.Cutoff = name[:loc[0]], name[loc[0]:]
		}
	case len(lines) > 1 && headerRe.MatchString(head):
		m := headerRe.FindStringSubmatch(head)
		name, rl.Cutoff = m[1], m[2]
	case len(lines) > 1 && !isItemLine(lines[0]) && !strings.ContainsFunc(head, unicode.IsDigit):
		name, rl.BareName = head, true
	default:
		return rl, false
	}
	var ok bool
	if rl.Restaurant, ok = restaurantName(name); !ok {
		return rl, false
	}
	itemish := 0
	for _, l := range lines[1:] {
		if isItemLine(l) {
			itemish++
		}
	}
	if rl.BareName && itemish != len(lines)-1 || itemish*2 < len(lines)-1 {
		return rl, false
	}
	rl.Lines = lines[1:]
	return rl, true
}

// parseClock reads the first time in s ("9:20", "by 14.00") as an hour and minute.
func parseClock(s string) (hour, min int, ok bool) {
	c := clockRe.FindStringSubmatch(s)
	if c == nil {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(c[1])
	min, _ = strconv.Atoi(c[2])
	return hour, min, hour < 24 && min < 60
}

// cutoffTime is the next time hour:min happens (trying both 12-hour halves),
// or the most recent one if it passed less than 30 minutes ago.
func cutoffTime(now time.Time, loc *time.Location, hour, min int) time.Time {
	if hour >= 13 {
		return nextAt(now, loc, []int{hour}, min)
	}
	return nextAt(now, loc, []int{hour % 12, hour%12 + 12}, min)
}

// nextAt is the next time one of hours:min happens, or the most recent one
// if it passed less than 30 minutes ago.
func nextAt(now time.Time, loc *time.Location, hours []int, min int) time.Time {
	now = now.In(loc)
	var best time.Time
	for day := -1; day <= 1; day++ {
		d := now.AddDate(0, 0, day)
		for _, h := range hours {
			t := time.Date(d.Year(), d.Month(), d.Day(), h, min, 0, 0, loc)
			if t.After(now.Add(-30*time.Minute)) && (best.IsZero() || t.Before(best)) {
				best = t
			}
		}
	}
	return best
}

// splitLine strips the bullet and the "2x" quantity from a list line.
func splitLine(raw string) (qty int, rest string) {
	s := strings.TrimSpace(strings.TrimLeft(clean(raw), "-•*·–— "))
	qty = 1
	if m := qtyRe.FindStringSubmatch(s); m != nil {
		qty, _ = strconv.Atoi(m[1])
		s = strings.TrimSpace(m[2])
	}
	return max(qty, 1), s
}

// parseLine reads one list line using known phrases (phraseKey -> item).
// It only succeeds when the item phrase is already known and the names are
// plain one-word names; "(Hakam spicy, Yasser)" carries per-person options,
// which the LLM splits into separate lines.
func parseLine(raw string, known map[string]string) (ItemLine, bool) {
	qty, rest := splitLine(raw)
	if m := namesRe.FindStringSubmatch(rest); m != nil {
		if item, ok := known[phraseKey(m[1])]; ok {
			if names, ok := parseNames(m[2]); ok && plainNames(names) {
				return ItemLine{Item: item, Qty: qty, Names: names}, true
			}
		}
	}
	if item, ok := known[phraseKey(rest)]; ok {
		return ItemLine{Item: item, Qty: qty}, true
	}
	return ItemLine{}, false
}

// learnPhrase remembers, for this order, which item a raw line's phrase meant,
// using the LLM's reading of that line.
func learnPhrase(raw string, l ItemLine, phrases map[string]string) {
	_, rest := splitLine(raw)
	if len(l.Names) > 0 {
		if m := namesRe.FindStringSubmatch(rest); m != nil {
			if names, ok := parseNames(m[2]); ok && namesKey(names) == namesKey(l.Names) {
				phrases[phraseKey(m[1])] = l.Item
			}
		}
		return
	}
	phrases[phraseKey(rest)] = l.Item
}

// parseNames reads "Hakam, Ouf,heba" or "amged 3, islam 1".
func parseNames(s string) ([]NameQty, bool) {
	var out []NameQty
	for _, p := range nameSepRe.Split(s, -1) {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n := NameQty{Name: p}
		if m := nameQty.FindStringSubmatch(p); m != nil {
			n.Name = m[1]
			n.Qty, _ = strconv.Atoi(m[2])
		}
		if len(strings.Fields(n.Name)) > 3 || strings.ContainsFunc(n.Name, unicode.IsDigit) {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0
}

// optionWords are words that describe an item, not a person.
var optionWords = map[string]bool{
	"spicy": true, "hot": true, "har": true, "7ar": true, "mild": true, "regular": true, "3adi": true, "normal": true,
	"no": true, "without": true, "extra": true, "with": true, "large": true, "medium": true, "small": true,
	"white": true, "dark": true, "meat": true, "milk": true, "sauce": true, "sugar": true, "ice": true, "iced": true,
}

// plainNames is true when every name is one word that isn't an option word.
func plainNames(names []NameQty) bool {
	for _, n := range names {
		f := strings.Fields(phraseKey(n.Name))
		if len(f) != 1 || optionWords[f[0]] {
			return false
		}
	}
	return true
}

var orderWords = map[string]bool{
	"add": true, "remove": true, "delete": true, "cancel": true, "close": true, "closing": true, "khalas": true,
	"zawed": true, "zawedly": true, "zawdly": true, "zawedli": true, "shil": true, "sheel": true, "shel": true,
	"ghayar": true, "change": true, "instead": true, "badal": true, "mine": true, "liya": true, "leya": true,
	"total": true, "delivery": true, "receipt": true, "ordering": true, "kaman": true, "kman": true,
	"price": true, "prices": true, "same": true, "also": true, "plus": true, "extra": true, "without": true,
	"from": true,
}

// looksLikeOrder decides whether a free-text message is worth an LLM call:
// it has a number, an order word, or a word from an item in the active orders.
func looksLikeOrder(text string, items []string) bool {
	if strings.ContainsFunc(text, unicode.IsDigit) {
		return true
	}
	words := strings.Fields(phraseKey(text))
	itemWords := map[string]bool{}
	for _, it := range items {
		for _, w := range strings.Fields(phraseKey(it)) {
			if len([]rune(w)) >= 4 {
				itemWords[w] = true
			}
		}
	}
	for i, w := range words {
		if orderWords[w] || itemWords[w] {
			return true
		}
		if w == "for" && i+1 < len(words) && words[i+1] == "me" {
			return true
		}
	}
	return false
}

// expandVariants splits a line whose names carry options into one line per
// option, counting each name entry as one unit:
//
//	5× 3 strips (Hakam spicy, Yasser, Aloush spicy, Aloush spicy, Yasser spicy)
//	-> 1× 3 strips (Yasser)
//	-> 4× 3 strips spicy (Hakam, Aloush 2, Yasser)
//
// It only splits when every option word is a known option word and the number
// of name entries equals the quantity; otherwise the line is returned as is.
func expandVariants(raw string) []string {
	qty, rest := splitLine(raw)
	m := namesRe.FindStringSubmatch(rest)
	if m == nil {
		return []string{raw}
	}
	entries, ok := parseNames(m[2])
	if !ok || len(entries) != qty {
		return []string{raw}
	}
	type group struct {
		option string
		order  []string
		count  map[string]int
	}
	var groups []*group
	byOption := map[string]*group{}
	split := false
	for _, e := range entries {
		if e.Qty > 0 {
			return []string{raw} // "amged 3" style counts: not one unit per entry
		}
		words := strings.Fields(e.Name)
		name, option := e.Name, ""
		if len(words) > 1 {
			opts := words[1:]
			for _, w := range opts {
				if !optionWords[phraseKey(w)] {
					return []string{raw}
				}
			}
			name, option = words[0], strings.Join(opts, " ")
			split = true
		}
		g, ok := byOption[strings.ToLower(option)]
		if !ok {
			g = &group{option: option, count: map[string]int{}}
			byOption[strings.ToLower(option)] = g
			groups = append(groups, g)
		}
		if g.count[name] == 0 {
			g.order = append(g.order, name)
		}
		g.count[name]++
	}
	if !split {
		return []string{raw}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].option == "" && groups[j].option != "" })
	item := strings.TrimRight(strings.TrimSpace(m[1]), " .,")
	var out []string
	for _, g := range groups {
		n := 0
		names := make([]string, len(g.order))
		for i, name := range g.order {
			n += g.count[name]
			names[i] = name
			if g.count[name] > 1 {
				names[i] = fmt.Sprintf("%s %d", name, g.count[name])
			}
		}
		it := item
		if g.option != "" {
			it += " " + g.option
		}
		out = append(out, fmt.Sprintf("%dx %s (%s)", n, it, strings.Join(names, ", ")))
	}
	return out
}
