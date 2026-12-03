package bot

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// This file reads order lists without the LLM. Anything it isn't sure about
// is left for the LLM.

var (
	headerRe = regexp.MustCompile(`(?i)^(.+?)\s+order\b(.*)$`)
	cutoffRe = regexp.MustCompile(`(?i)(?:cut+\s*-?\s*off|by|till|until)\s*:?\s*(\d{1,2})[:.](\d{2})`)
	qtyRe    = regexp.MustCompile(`(?i)^(\d{1,3})\s*[x×]\s*(.*)$`)
	namesRe  = regexp.MustCompile(`^(.*?)\s*\(([^()]*)\)[\s.,;:]*$`)
	nameQty  = regexp.MustCompile(`^(.*?)\s+(\d{1,3})$`)
)

// rawList is a message shaped like "<Restaurant> order [cutoff 9:20]:" + item lines.
type rawList struct {
	Restaurant string
	Hour, Min  int // cutoff, if HasCutoff
	HasCutoff  bool
	Lines      []string
}

// parseList recognizes a list by its header. The header must name a short
// restaurant and most following lines must look like items (bullet or "2x").
func parseList(text string) (rawList, bool) {
	var rl rawList
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = clean(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) < 2 {
		return rl, false
	}
	m := headerRe.FindStringSubmatch(lines[0])
	if m == nil {
		return rl, false
	}
	rl.Restaurant = strings.Trim(m[1], " -:*•")
	if rl.Restaurant == "" || len(strings.Fields(rl.Restaurant)) > 4 {
		return rl, false
	}
	if c := cutoffRe.FindStringSubmatch(m[2]); c != nil {
		rl.Hour, _ = strconv.Atoi(c[1])
		rl.Min, _ = strconv.Atoi(c[2])
		rl.HasCutoff = rl.Hour < 24 && rl.Min < 60
	}
	itemish := 0
	for _, l := range lines[1:] {
		if strings.ContainsAny(l[:1], "-•*·–—") || qtyRe.MatchString(l) {
			itemish++
		}
	}
	if itemish*2 < len(lines)-1 {
		return rl, false
	}
	rl.Lines = lines[1:]
	return rl, true
}

// cutoffTime is the next time hour:min happens (trying both 12-hour halves),
// or the most recent one if it passed less than 30 minutes ago.
func cutoffTime(now time.Time, loc *time.Location, hour, min int) time.Time {
	now = now.In(loc)
	var best time.Time
	for day := -1; day <= 1; day++ {
		d := now.AddDate(0, 0, day)
		for _, h := range []int{hour % 12, hour%12 + 12} {
			if hour >= 13 && h != hour {
				continue
			}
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
// It only succeeds when the item phrase is already known.
func parseLine(raw string, known map[string]string) (ItemLine, bool) {
	qty, rest := splitLine(raw)
	if m := namesRe.FindStringSubmatch(rest); m != nil {
		if item, ok := known[phraseKey(m[1])]; ok {
			if names, ok := parseNames(m[2]); ok {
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
	for _, p := range regexp.MustCompile(`\s*(?:,|&|\band\b|،)\s*`).Split(s, -1) {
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

// phraseKey makes item phrases comparable: lower case, punctuation as spaces.
func phraseKey(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return unicode.ToLower(r)
		default:
			return ' '
		}
	}, s)
	return strings.Join(strings.Fields(s), " ")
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
