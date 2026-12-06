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
