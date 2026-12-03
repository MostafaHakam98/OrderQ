package api

import (
	"strings"
	"testing"
)

// The Baraka receipt as Gemini read it from the photo (Arabic, 13 lines, 21 items).
func barakaReceipt(c []Candidate) Receipt {
	return Receipt{
		IsReceipt: true,
		Items: []ReceiptItem{
			{"وجبه استربس 3 قطع عادي", "", 1, 155},       // R1
			{"وجبه استربس 5 قطع عادي", "", 1, 215},       // R2
			{"Ranch sauce", "", 2, 60},                   // R3
			{"وجبه البركه", "نصف فرخة صدور", 1, 270},     // R4
			{"وجبه البركه", "نصف فرخة", 1, 240},          // R5
			{"sweet chili sauce", "", 2, 60},             // R6
			{"فته زنجر باربكيو حار", "", 1, 165},         // R7
			{"وجبه استربس 3قطع حار", "", 4, 620},         // R8
			{"Barbecue Sauce", "", 1, 30},                // R9
			{"عيش كيزر", "", 2, 10},                      // R10
			{"وجبه البركه", "نصف فرخة وراك حار", 1, 240}, // R11
			{"وجبه استربس 5قطع حار", "", 3, 645},         // R12
			{"وجبه البركه", "نصف فرخة حار", 1, 240},      // R13
		},
		Subtotal:   2950,
		Fees:       []Fee{{"خدمة التوصيل", "delivery", 31}},
		Total:      2981,
		Candidates: c,
	}
}

const barakaFixed = `Order Baraka:
5× 3 strips (Hakam spicy, Yasser, Aloush spicy, Aloush spicy, Yasser spicy)
4× 5 strips (Aloush, Hakam spicy, Yasser spicy, Aloush spicy)
2× ranch sauce (Hakam, Aloush)
2× wagbet Baraka (Yasser, Hakam spicy)
1× wagbet Baraka spicy dark meat (Aloush)
2× sweet chili sauce (Yasser, Hakam)
1× fattah barbecue spicy (Hakam)
1× BBQ sauce (Aloush)
1× wagbet Baraka 3adi white meat (Yasser)
2× 3eish (Hakam, Yasser)`

func runBaraka(t *testing.T, list string, c []Candidate) (*harness, *Order) {
	t.Helper()
	h := newHarness(t)
	h.b.dev = true
	h.llm.fn = fakeListReader
	me := Member{ID: "100", Name: "Abdallah"}
	id := h.say(me, nil, func(m *Message) { m.Text = "as hakam: " + list })
	if h.msg.reactions[id] != ReactOK {
		t.Fatalf("list: %q %s", h.msg.reactions[id], h.b.reasons["g/"+id])
	}
	h.say(me, &Interpretation{Intent: IntentClose, Confident: true}, func(m *Message) { m.Text = "as hakam: khalas ordering" })
	h.llm.receipt = barakaReceipt(c)
	id = h.say(me, nil, func(m *Message) { m.Text = "as aloush: receipt"; m.ImageID = "jpeg" })
	if h.msg.reactions[id] != ReactOK {
		t.Fatalf("receipt: %q %s", h.msg.reactions[id], h.b.reasons["g/"+id])
	}
	return h, h.b.orders[0]
}

func checkBarakaSplit(t *testing.T, o *Order) {
	t.Helper()
	want := map[string]int64{"Hakam": 85033, "Yasser": 108034, "Aloush": 105033}
	if len(o.Shares) != 3 {
		t.Fatalf("shares: %+v", o.Shares)
	}
	for _, s := range o.Shares {
		if want[s.Name] != s.Amount {
			t.Errorf("%s: %s, want %s", s.Name, egp(s.Amount), egp(want[s.Name]))
		}
	}
}

func TestBarakaMatchesReceipt(t *testing.T) {
	// Lines: 1 3 strips, 2 3 strips spicy, 3 5 strips, 4 5 strips spicy, 5 ranch,
	// 6 wagbet, 7 wagbet spicy, 8 dark meat, 9 sweet chili, 10 fatta, 11 BBQ,
	// 12 white meat, 13 3eish.
	h, o := runBaraka(t, barakaFixed, []Candidate{
		{1, 1, true}, {1, 8, false}, {2, 8, true}, {3, 2, true}, {4, 12, true}, {5, 3, true},
		{6, 5, true}, {6, 13, false}, {7, 13, true}, {8, 11, true}, {9, 6, true}, {10, 7, true},
		{11, 9, true}, {12, 4, true}, {13, 10, true},
	})
	lines := o.combined()
	if len(lines) != 13 || lines[1].Item != "3 strips spicy" || lines[1].Qty != 4 {
		t.Fatalf("lines: %d, line 2 %+v", len(lines), lines[1].CombinedLine)
	}
	checkBarakaSplit(t, o)
	if len(o.Notes) != 0 {
		t.Fatalf("unexpected notes: %v", o.Notes)
	}
	aliases, _ := h.st.Aliases("Baraka")
	if aliases["3 strips spicy"] != "وجبه استربس 3قطع حار" || aliases["wagbet baraka 3adi white meat"] != "وجبه البركه (نصف فرخة صدور)" {
		t.Fatalf("aliases: %v", aliases)
	}
}

func TestBarakaOriginalMessageDiffersFromReceipt(t *testing.T) {
	// The message as first sent: 2 regular + 3 spicy 3-strips (receipt: 1 + 4),
	// and two plain wagbet Baraka (receipt: one regular, one spicy).
	original := strings.Replace(strings.Replace(barakaFixed,
		"(Hakam spicy, Yasser, Aloush spicy, Aloush spicy, Yasser spicy)",
		"(Hakam spicy, Yasser, Aloush, Aloush spicy, Yasser spicy)", 1),
		"(Yasser, Hakam spicy)", "(Yasser, Hakam)", 1)
	// Lines: 1 3 strips (2), 2 3 strips spicy (3), 3 5 strips, 4 5 strips spicy, 5 ranch,
	// 6 wagbet (2), 7 dark meat, 8 sweet chili, 9 fatta, 10 BBQ, 11 white meat, 12 3eish.
	h, o := runBaraka(t, original, []Candidate{
		{1, 1, true}, {1, 8, false}, {2, 8, true}, {3, 2, true}, {4, 12, true}, {5, 3, true},
		{6, 5, true}, {6, 13, false}, {7, 11, true}, {8, 6, true}, {9, 7, true},
		{10, 9, true}, {11, 4, true}, {12, 10, true},
	})
	checkBarakaSplit(t, o) // same prices, so the same split
	split := h.msg.sent[len(h.msg.sent)-1].text
	t.Log("\n" + split)
	if len(o.Notes) != 2 || !strings.Contains(split, "Not as ordered") {
		t.Fatalf("notes: %v", o.Notes)
	}
	aliases, _ := h.st.Aliases("Baraka")
	if _, ok := aliases["3 strips"]; ok {
		t.Fatalf("learned from a line that wasn't as ordered: %v", aliases)
	}
	if _, ok := aliases["wagbet baraka"]; ok {
		t.Fatalf("learned from a line that wasn't as ordered: %v", aliases)
	}
}
