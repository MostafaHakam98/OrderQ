package api

import (
	"context"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"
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

// A closed order nobody splits (an abandoned or test order) is deleted a day
// after closing, so it stops catching prices and totals meant for other orders.
func TestClosedOrderExpiresAfterADay(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	o := h.b.orders[0]
	if o.Status != StatusClosed || !o.ClosedAt.Equal(h.now) {
		t.Fatalf("status %s, closed at %v", o.Status, o.ClosedAt)
	}
	h.now = h.now.Add(23 * time.Hour)
	h.b.Tick(context.Background())
	if len(h.b.orders) != 1 {
		t.Fatal("deleted before a day")
	}
	h.now = h.now.Add(time.Hour)
	h.b.Tick(context.Background())
	if stored, _ := h.st.LoadOrders(); len(h.b.orders) != 0 || len(stored) != 0 {
		t.Fatal("closed order kept past a day")
	}
}

// Opening without a mention isn't silently dropped: 🤔, and "?" says why.
func TestOpenWithoutMentionExplains(t *testing.T) {
	h := newHarness(t)
	h.open(ali) // an active order, so the chatter filter lets the message through
	id := h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Lamada", CloseInMinutes: 60},
		text("order from lamada in an hour"))
	if h.msg.reactions[id] != ReactHuh || len(h.b.orders) != 1 {
		t.Fatalf("reaction %q, %d orders", h.msg.reactions[id], len(h.b.orders))
	}
	if why := h.b.reasons["g/"+id]; !strings.Contains(why, "@orderbot order from Lamada") {
		t.Fatalf("reason: %q", why)
	}
}

func TestWhoShowsCountsOnlyWhenUseful(t *testing.T) {
	for _, c := range []struct {
		l    Line
		want string
	}{
		{Line{Qty: 1, Names: []NameQty{{Name: "Omar", Qty: 1}}}, "Omar"},
		{Line{Qty: 4, Names: []NameQty{{Name: "amged", Qty: 3}, {Name: "islam", Qty: 1}}}, "amged 3, islam 1"},
		{Line{Qty: 4, Names: []NameQty{{Name: "amged", Qty: 2}}}, "amged 2"},
		{Line{Qty: 2, Names: []NameQty{{Name: "amged"}, {Name: "islam"}}}, "amged, islam"},
	} {
		if got := c.l.who(); got != c.want {
			t.Errorf("who() = %q, want %q", got, c.want)
		}
	}
}
