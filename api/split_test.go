package api

import (
	"math/big"
	"strings"
	"testing"
)

func rats(vs ...int64) []*big.Rat {
	out := make([]*big.Rat, len(vs))
	for i, v := range vs {
		out[i] = big.NewRat(v, 1)
	}
	return out
}

func sum(vs []int64) (s int64) {
	for _, v := range vs {
		s += v
	}
	return s
}

func TestSplitAmounts(t *testing.T) {
	// Two people: 100 and 300 EGP of items, total 460 with 20 delivery.
	// extras = 460-20-400 = 40 -> 10 and 30; delivery 10 each.
	got, err := splitAmounts(rats(10000, 30000), 46000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != 12000 || got[1] != 34000 {
		t.Fatalf("got %v", got)
	}
}

func TestSplitAmountsLeftoverPiasters(t *testing.T) {
	// Three equal people, 100.00 total, no delivery: 33.33 each + 1 piaster leftover.
	got, err := splitAmounts(rats(1000, 1000, 1000), 10000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sum(got) != 10000 {
		t.Fatalf("sum %d != total, got %v", sum(got), got)
	}
	// The largest share (ties keep order) gets the leftover piaster.
	if got[0] != 3334 || got[1] != 3333 || got[2] != 3333 {
		t.Fatalf("got %v", got)
	}
}

func TestSplitAmountsAlwaysAddsUp(t *testing.T) {
	cases := []struct {
		own             []int64
		total, delivery int64
	}{
		{[]int64{8500, 1500, 12000, 4000, 4000, 9900, 3333}, 61200, 2500},
		{[]int64{1, 2, 3}, 1000, 7},
		{[]int64{5000, 0, 2500}, 6000, 1000}, // discount: total below items
	}
	for _, c := range cases {
		got, err := splitAmounts(rats(c.own...), c.total, c.delivery)
		if err != nil {
			t.Fatal(err)
		}
		if sum(got) != c.total {
			t.Fatalf("%v: sum %d != %d", c.own, sum(got), c.total)
		}
		for i, o := range c.own {
			if o == 0 && got[i] != 0 {
				t.Fatalf("person with nothing pays %d", got[i])
			}
		}
	}
}

func TestSplitAmountsErrors(t *testing.T) {
	if _, err := splitAmounts(rats(0, 0), 1000, 0); err == nil {
		t.Fatal("want error for no prices")
	}
	if _, err := splitAmounts(rats(1000), 1000, 2000); err == nil {
		t.Fatal("want error for delivery above total")
	}
	if _, err := splitAmounts(rats(1000), 0, 0); err == nil {
		t.Fatal("want error for zero total")
	}
}

func TestLineShares(t *testing.T) {
	// 4 x 85 between two names without counts: 170 each.
	l := &Line{Qty: 4, Names: []NameQty{{Name: "amged"}, {Name: "islam"}}}
	got := lineShares(l, big.NewRat(8500, 1))
	if got[0].Cmp(big.NewRat(17000, 1)) != 0 || got[1].Cmp(big.NewRat(17000, 1)) != 0 {
		t.Fatalf("got %v", got)
	}
	// Explicit counts: amged 3, islam 1.
	l = &Line{Qty: 4, Names: []NameQty{{Name: "amged", Qty: 3}, {Name: "islam", Qty: 1}}}
	got = lineShares(l, big.NewRat(8500, 1))
	if got[0].Cmp(big.NewRat(25500, 1)) != 0 || got[1].Cmp(big.NewRat(8500, 1)) != 0 {
		t.Fatalf("got %v", got)
	}
	// Mixed: 5 items, amged 3, islam and omar share the rest.
	l = &Line{Qty: 5, Names: []NameQty{{Name: "amged", Qty: 3}, {Name: "islam"}, {Name: "omar"}}}
	got = lineShares(l, big.NewRat(1000, 1))
	if got[0].Cmp(big.NewRat(3000, 1)) != 0 || got[1].Cmp(big.NewRat(1000, 1)) != 0 || got[2].Cmp(big.NewRat(1000, 1)) != 0 {
		t.Fatalf("got %v", got)
	}
}

// "remove 3 corto" cuts a line to 2 but leaves amged's count of 3. The split
// must not go out: it would charge amged for 3 and take the extra off nada's
// unrelated share.
func TestNoSplitWhenNamesCountMoreThanTheLine(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, list([]ItemLine{
		{Item: "corto", Qty: 5, Names: []NameQty{{Name: "amged", Qty: 3}, {Name: "islam"}, {Name: "omar"}}},
		{Item: "pan swiss", Qty: 1, Names: names("nada")},
	}))
	h.say(islam, changes(Op{Op: OpRemove, Item: "corto", Qty: 3}))
	o := h.b.orders[0]
	if o.Lines[0].Qty != 2 {
		t.Fatalf("corto qty %d, want 2", o.Lines[0].Qty)
	}
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true,
		Prices: []Price{{Line: 1, UnitPrice: 10}, {Line: 2, UnitPrice: 20}}})
	id := h.say(islam, &Interpretation{Intent: IntentSetTotal, Confident: true, Total: 40})
	if h.msg.reactions[id] != ReactHuh || o.Status != StatusClosed || len(o.Shares) != 0 {
		t.Fatalf("split posted: status %s, shares %d", o.Status, len(o.Shares))
	}
	if why := h.why(id); !strings.Contains(why, "corto has 2, but its names (amged 3, islam, omar) count more") {
		t.Fatalf("reason: %s", why)
	}
}

func TestMoney(t *testing.T) {
	if piasters(83.37) != 8337 || piasters(85) != 8500 {
		t.Fatal("piasters")
	}
	if egp(8337) != "83.37" || egp(5) != "0.05" || egp(-150) != "-1.50" {
		t.Fatal("egp")
	}
}
