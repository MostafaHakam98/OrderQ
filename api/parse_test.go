package api

import (
	"strings"
	"testing"
	"time"
)

const costa5 = "Costa Order Cuttoff 9:20:\n\n- 3x cappuccino massimo skimmed. (Hakam, Ouf,heba)\n- ⁠1x cappuccino M (jumana)\n- ⁠1x cappuccino massimo (coconut milk) (yasmina)\n- ⁠1x pan swiss labnah zaatar (yasmina)\n- ⁠1x flat white coconut milk (menna)\n- ⁠1xcorto(peter)\n- ⁠1x cappuccino M (almond milk) (nada)"

func TestParseList(t *testing.T) {
	loc, _ := time.LoadLocation("Africa/Cairo")
	now := time.Date(2026, 11, 17, 13, 6, 0, 0, loc)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 17, h, m, 0, 0, loc) }
	cases := []struct {
		text, restaurant string
		lines            int
		closes           time.Time // zero: no cutoff in the header
	}{
		{costa5, "Costa", 7, at(21, 20)},
		{"Lamada order:\n- 4x crispy zinger tortella(amged, islam)\n- ⁠double lambirger (david)", "Lamada", 2, time.Time{}},
		{"Order Baraka:\n5× 3 strips (Hakam spicy, Yasser)\n2× ranch sauce (Hakam, Aloush)", "Baraka", 2, time.Time{}},
		{"Order from Costa cutoff 9:20:\n- 1x corto (peter)", "Costa", 1, at(21, 20)},
		// From the real group:
		{"Ordering abo youness in 10 mins (1 pm)\n1/3 chicken breast (yasser)", "abo youness", 1, at(13, 16)},
		{"Ordering abo youness in 10 mins (1 pm)\n2* 1/3 chicken breast (yasser,hussein)\n1* chicken shawrma sandwich large(vero)\n1x medium chicken shawerma sandwich", "abo youness", 3, at(13, 16)},
		{"Gad\n2x foul ma5sos(aloush, yasser)\n1x gebna mashweya (aloush)\n1x Mix(yasser)", "Gad", 3, time.Time{}},
		{"Order sultan ayoub cutoff 2:30", "sultan ayoub", 0, at(14, 30)},
		// The bot mentioned on the header, or on a line of its own.
		{"@Qcrumb order abo younes 1:10\n1x 1/3 grilled chicken breast (yasser)", "abo younes", 1, at(13, 10)},
		{"@Qcrumb ordering abo younes at 1:10\n1x 1/3 grilled chicken breast (yasser)", "abo younes", 1, at(13, 10)},
		{"@Qcrumb\nOrdering abo younes at 1:10\n1x 1/3 grilled chicken breast (yasser)", "abo younes", 1, at(13, 10)},
		{"Abo Younes order @Qcrumb\n1x 1/3 grilled chicken breast (yasser)", "Abo Younes", 1, time.Time{}},
		{"Order baraka:\n- 2x3 strips (hakam,david)\n- ⁠5 strips (hossam, hussein(spicy))\n- ⁠ranch sauce (hussein)", "baraka", 3, time.Time{}},
	}
	for _, c := range cases {
		rl, ok := parseList(c.text)
		if !ok || rl.Restaurant != c.restaurant || len(rl.Lines) != c.lines {
			t.Fatalf("%q: got %+v %v", c.text, rl, ok)
		}
		w, closes := parseWhen(rl.Cutoff, now, loc)
		if c.closes.IsZero() != !w.OK || w.OK && !closes.Equal(c.closes) {
			t.Fatalf("%q: cutoff %q closes %s, want %s", c.text, rl.Cutoff, closes, c.closes)
		}
	}
	for _, s := range []string{
		"who wants to order from costa today?",
		"I think we should order\nsomething later\nmaybe pizza",
		"Costa order:",
		"Ha order now",
		"order now",
		"Ordering in 10 mins",
		"Wait\n2x foul (aloush)",
		"Updated list\n2x foul (aloush)\n1x mix (yasser)",
		"Gad\nthey have foul today\n2x foul (aloush)",
		"Nabil: 249.48\nHussein: 249.48",
		"@Qcrumb\n1x 1/3 grilled chicken breast (yasser)", // no restaurant: left to the model
	} {
		if rl, ok := parseList(s); ok {
			t.Fatalf("not a list but parsed: %q -> %+v", s, rl)
		}
	}
}

func TestParseWhen(t *testing.T) {
	loc, _ := time.LoadLocation("Africa/Cairo")
	now := time.Date(2026, 11, 17, 13, 57, 0, 0, loc)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 17, h, m, 0, 0, loc) }
	for s, want := range map[string]time.Time{
		"Cutoff 2:10":   at(14, 10),
		"Cutoff 2pm":    at(14, 0),
		"cutoff 2":      at(14, 0),
		"by 1:30 pm":    at(13, 30),
		"in 20 mins":    at(14, 17),
		"till 14.30":    at(14, 30),
		"cutoff 9:20am": time.Date(2026, 11, 18, 9, 20, 0, 0, loc),
	} {
		if w, got := parseWhen(s, now, loc); !w.OK || !got.Equal(want) {
			t.Errorf("%q: got %s (%v), want %s", s, got, w.OK, want)
		}
	}
	for _, s := range []string{"Costa wsal", "2 strips", "cutoff soon"} {
		if w, _ := parseWhen(s, now, loc); w.OK {
			t.Errorf("%q: read a time", s)
		}
	}
}

func TestIsCloseMessage(t *testing.T) {
	for _, s := range []string{"🔒🔒", "Ha order now", "Ordered", "khalas talabt", "Ordering now", "closed", "I'm ordering now"} {
		if !isCloseMessage(s) {
			t.Errorf("missed %q", s)
		}
	}
	for _, s := range []string{"Ordering abo youness in 10 mins (1 pm)", "Had 3ayz costa ?", "order from lamada", "Costa wsal", "Wait", "🔒 the door"} {
		if isCloseMessage(s) {
			t.Errorf("not a close: %q", s)
		}
	}
}

func TestParseLine(t *testing.T) {
	known := map[string]string{
		phraseKey("cappuccino massimo skimmed"):        "Cappuccino (Massimo, Skimmed Milk, Regular)",
		phraseKey("cappuccino massimo (coconut milk)"): "Cappuccino (Massimo, Coconut Milk, Regular)",
		phraseKey("corto"):                             "Classic Corto (Full Cream Milk, Regular)",
		phraseKey("sweet chilli sauce"):                "sweet chilli sauce",
	}
	cases := []struct {
		raw   string
		item  string
		qty   int
		names []string
	}{
		{"- 3x cappuccino massimo skimmed. (Hakam, Ouf,heba)", "Cappuccino (Massimo, Skimmed Milk, Regular)", 3, []string{"Hakam", "Ouf", "heba"}},
		{"- ⁠1x cappuccino massimo (coconut milk) (yasmina)", "Cappuccino (Massimo, Coconut Milk, Regular)", 1, []string{"yasmina"}},
		{"- ⁠1xcorto(peter)", "Classic Corto (Full Cream Milk, Regular)", 1, []string{"peter"}},
		{"- 2x sweet chilli sauce", "sweet chilli sauce", 2, nil},
		{"- cappuccino massimo (coconut milk)", "Cappuccino (Massimo, Coconut Milk, Regular)", 1, nil},
	}
	for _, c := range cases {
		l, ok := parseLine(c.raw, known)
		if !ok || l.Item != c.item || l.Qty != c.qty || len(l.Names) != len(c.names) {
			t.Fatalf("%q: got %+v %v", c.raw, l, ok)
		}
		for i, n := range c.names {
			if l.Names[i].Name != n {
				t.Fatalf("%q: names %+v", c.raw, l.Names)
			}
		}
	}
	if _, ok := parseLine("- 1x flat white coconut milk (menna)", known); ok {
		t.Fatal("unknown item parsed")
	}
	// Per-person options and option words in parentheses go to the LLM.
	for _, raw := range []string{"5× corto (Hakam spicy, Yasser)", "1x corto (spicy)", "1x corto (no sugar)"} {
		if l, ok := parseLine(raw, known); ok {
			t.Fatalf("%q parsed as %+v", raw, l)
		}
	}
	l, ok := parseLine("- 4x cappuccino massimo skimmed (amged 3, islam 1)", known)
	if !ok || l.Names[0].Qty != 3 || l.Names[1].Qty != 1 {
		t.Fatalf("counts: %+v", l)
	}
}

func TestLearnPhrase(t *testing.T) {
	phrases := map[string]string{}
	learnPhrase("- 2x cappuccino massimo skimmed. (Hakam, Ouf)", ItemLine{Item: "cappuccino massimo skimmed", Qty: 2,
		Names: []NameQty{{Name: "Hakam"}, {Name: "Ouf"}}}, phrases)
	learnPhrase("- 2x sweet chilli sauce", ItemLine{Item: "sweet chilli sauce", Qty: 2}, phrases)
	// The next repost has a new name and quantity but the same phrase.
	l, ok := parseLine("- 3x cappuccino massimo skimmed. (Hakam, Ouf,heba)", phrases)
	if !ok || l.Item != "cappuccino massimo skimmed" || l.Qty != 3 || len(l.Names) != 3 {
		t.Fatalf("got %+v %v", l, ok)
	}
	if _, ok := parseLine("- sweet chilli sauce", phrases); !ok {
		t.Fatal("unnamed phrase not learned")
	}
}

func TestCutoffTime(t *testing.T) {
	loc, _ := time.LoadLocation("Africa/Cairo")
	at := func(h, m int) time.Time { return time.Date(2026, 12, 3, h, m, 0, 0, loc) }
	cases := []struct {
		now       time.Time
		hour, min int
		want      time.Time
	}{
		{at(8, 50), 9, 20, at(9, 20)},
		{at(9, 25), 9, 20, at(9, 20)},                   // just passed: close now
		{at(12, 0), 1, 30, at(13, 30)},                  // 1:30 after noon means 13:30
		{at(10, 30), 9, 20, at(21, 20)},                 // long passed: next 9:20 is 21:20
		{at(23, 50), 0, 10, at(0, 10).AddDate(0, 0, 1)}, // after midnight
		{at(8, 0), 14, 0, at(14, 0)},
	}
	for _, c := range cases {
		if got := cutoffTime(c.now, loc, c.hour, c.min); !got.Equal(c.want) {
			t.Fatalf("now %s cutoff %d:%02d: got %s want %s", c.now.Format("15:04"), c.hour, c.min, got, c.want)
		}
	}
}

func TestLooksLikeOrder(t *testing.T) {
	items := []string{"Cappuccino (Medio, Coconut Milk, Regular)", "pan swiss labnah zaatar"}
	for _, s := range []string{"add 1 pepsi", "zawedly batates", "one more cappuccino please", "labnah for me too", "total 612"} {
		if !looksLikeOrder(s, items) {
			t.Fatalf("missed %q", s)
		}
	}
	for _, s := range []string{"good morning", "who's coming to the office?", "haha ok"} {
		if looksLikeOrder(s, items) {
			t.Fatalf("chatter sent to the LLM: %q", s)
		}
	}
}

func TestExpandVariants(t *testing.T) {
	cases := map[string][]string{
		"5× 3 strips (Hakam spicy, Yasser, Aloush spicy, Aloush spicy, Yasser spicy)": {
			"1x 3 strips (Yasser)", "4x 3 strips spicy (Hakam, Aloush 2, Yasser)"},
		"4× 5 strips (Aloush, Hakam spicy, Yasser spicy, Aloush spicy)": {
			"1x 5 strips (Aloush)", "3x 5 strips spicy (Hakam, Yasser, Aloush)"},
		"2× wagbet Baraka (Yasser, Hakam spicy)": {"1x wagbet Baraka (Yasser)", "1x wagbet Baraka spicy (Hakam)"},
		// Not split: plain names, wrong count, unknown option words, explicit counts.
		"2× ranch sauce (Hakam, Aloush)":                 {"2× ranch sauce (Hakam, Aloush)"},
		"3× 3 strips (Hakam spicy, Yasser)":              {"3× 3 strips (Hakam spicy, Yasser)"},
		"2× 3 strips (Hakam onion, Yasser)":              {"2× 3 strips (Hakam onion, Yasser)"},
		"4x corto (amged 3, islam 1)":                    {"4x corto (amged 3, islam 1)"},
		"1x cappuccino massimo (coconut milk) (yasmina)": {"1x cappuccino massimo (coconut milk) (yasmina)"},
	}
	for in, want := range cases {
		got := expandVariants(in)
		if strings.Join(got, " | ") != strings.Join(want, " | ") {
			t.Errorf("%q:\n got  %q\n want %q", in, got, want)
		}
	}
	// The split lines parse back with the right shares.
	l, ok := parseLine("4x 3 strips spicy (Hakam, Aloush 2, Yasser)", map[string]string{phraseKey("3 strips spicy"): "S"})
	if !ok || l.Qty != 4 || l.Names[1].Qty != 2 || l.Names[0].Qty != 0 {
		t.Fatalf("parse back: %+v %v", l, ok)
	}
}

func TestSameName(t *testing.T) {
	known := map[string]string{"hazem": "1", "hatem": "2", "marven": "3"}
	resolve := func(n string) string { return known[norm(n)] }
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"Marevn", "Marven", true}, // swapped letters
		{"Marvn", "Marven", true},  // a letter missing
		{"abdelaziz", "abdelazziz", true},
		{"Hazem", "Hatem", false}, // two people the bot knows
		{"Omar", "Amr", false},    // too short to guess
		{"david", "dina", false},
		{"Abdallah", "Abdelaziz", false},
	} {
		if got := sameName(c.a, c.b, resolve); got != c.same {
			t.Errorf("%s / %s: %v", c.a, c.b, got)
		}
	}
}
