package api

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

func TestParseListMultiByteBullets(t *testing.T) {
	for _, b := range []string{"•", "·", "–", "—"} {
		text := "Lamada order:\n" + b + " crispy zinger tortella (amged)\n" + b + " double lambirger (david)"
		if rl, ok := parseList(text); !ok || len(rl.Lines) != 2 {
			t.Errorf("bullet %q: ok=%v lines=%v", b, ok, rl.Lines)
		}
	}
}

func TestPriceMapJSON(t *testing.T) {
	m := PriceMap{"latte": big.NewRat(8500, 1), "corto": big.NewRat(10000, 3)}
	b, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(b), `"latte":8500`) || !strings.Contains(string(b), `"corto":"10000/3"`) {
		t.Fatalf("marshal: %s %v", b, err)
	}
	var back PriceMap
	if err := json.Unmarshal(b, &back); err != nil || back["corto"].Cmp(big.NewRat(10000, 3)) != 0 || back["latte"].Cmp(big.NewRat(8500, 1)) != 0 {
		t.Fatalf("unmarshal: %v %v", back, err)
	}
	// Orders saved before prices were exact hold plain integers.
	var old struct {
		Prices PriceMap `json:"prices,omitempty"`
	}
	if err := json.Unmarshal([]byte(`{"prices":{"latte":8500}}`), &old); err != nil || old.Prices["latte"].Cmp(big.NewRat(8500, 1)) != 0 {
		t.Fatalf("legacy: %v %v", old.Prices, err)
	}
}

func receiptFor(items []ReceiptItem, subtotal, total float64, fees ...Fee) ([]*combinedLine, Receipt) {
	var lines []*combinedLine
	var cands []Candidate
	for i, it := range items {
		lines = append(lines, &combinedLine{CombinedLine: CombinedLine{N: i + 1, Item: it.Name, Qty: it.Qty}, key: norm(it.Name), who: []string{"x"}})
		cands = append(cands, Candidate{OrderLine: i + 1, ReceiptItem: i + 1, SameItem: true})
	}
	return lines, Receipt{IsReceipt: true, Items: items, Subtotal: subtotal, Fees: fees, Total: total, Candidates: cands}
}

func TestMatchReceiptExactUnitPrice(t *testing.T) {
	lines, r := receiptFor([]ReceiptItem{{Name: "Corto", Qty: 3, LinePrice: 100}}, 100, 100)
	prices, _, _, err := matchReceipt(lines, r)
	if err != nil {
		t.Fatal(err)
	}
	if got := prices["corto"]; got.Cmp(big.NewRat(10000, 3)) != 0 {
		t.Fatalf("unit price %v, want 10000/3", got)
	}
}
