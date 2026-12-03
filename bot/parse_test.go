package bot

import (
	"testing"
	"time"
)

const costa5 = "Costa Order Cuttoff 9:20:\n\n- 3x cappuccino massimo skimmed. (Hakam, Ouf,heba)\n- ⁠1x cappuccino M (jumana)\n- ⁠1x cappuccino massimo (coconut milk) (yasmina)\n- ⁠1x pan swiss labnah zaatar (yasmina)\n- ⁠1x flat white coconut milk (menna)\n- ⁠1xcorto(peter)\n- ⁠1x cappuccino M (almond milk) (nada)"

func TestParseList(t *testing.T) {
	rl, ok := parseList(costa5)
	if !ok || rl.Restaurant != "Costa" || !rl.HasCutoff || rl.Hour != 9 || rl.Min != 20 || len(rl.Lines) != 7 {
		t.Fatalf("got %+v %v", rl, ok)
	}
	if rl, ok := parseList("Lamada order:\n- 4x crispy zinger tortella(amged, islam)\n- ⁠double lambirger (david)"); !ok || rl.Restaurant != "Lamada" || rl.HasCutoff {
		t.Fatalf("lamada: %+v %v", rl, ok)
	}
	for _, s := range []string{
		"who wants to order from costa today?",
		"I think we should order\nsomething later\nmaybe pizza",
		"Costa order:",
	} {
		if _, ok := parseList(s); ok {
			t.Fatalf("not a list but parsed: %q", s)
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
			t.Fatalf("chatter sent to LLM: %q", s)
		}
	}
}
