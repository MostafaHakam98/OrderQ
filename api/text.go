package api

import (
	"strings"
	"unicode"
)

// Text people write is compared through these keys. They are also the keys
// the store keeps things under, so changing one changes what stored data
// matches.

// clean removes invisible characters (U+2060, U+200B-U+200F, U+FEFF, ...
// from copy-pastes) and extra spaces but keeps case.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// norm makes text comparable: clean and lower case. Restaurants, items and
// written names are keyed by it.
func norm(s string) string { return strings.ToLower(clean(s)) }

// typoDistance is how many single-letter edits turn a into b: insertions,
// deletions, substitutions, and swaps of two neighbours ("Marevn").
func typoDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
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
