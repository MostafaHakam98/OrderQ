package api

import (
	"context"
	"math/big"
	"strings"
	"testing"

	"orderbot/store"
)

// priceStore is a store that keeps learned prices.
type priceStore struct {
	*store.Store
	prices map[string]map[string]*big.Rat
}

func (p *priceStore) LearnPrices(restaurant string, prices map[string]*big.Rat) error {
	p.prices[restaurant] = prices
	return nil
}

func TestSharesListTheirItems(t *testing.T) {
	h := newHarness(t)
	ps := &priceStore{Store: h.st, prices: map[string]map[string]*big.Rat{}}
	h.config.Store = ps
	h.restart()

	h.open(islam)
	h.say(islam, list([]ItemLine{
		{Item: "crispy zinger tortella", Qty: 3, Names: names("amged", "islam")},
		{Item: "sauce gebna", Qty: 2},
	}))
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Total: 300, Delivery: 20, Prices: []Price{{1, 80}, {2, 10}}})

	o := h.b.orders[0]
	if o.Status != StatusSplit {
		t.Fatalf("status %s", o.Status)
	}
	got := map[string]map[string][2]string{} // share -> item -> units, cost
	for _, s := range o.Shares {
		got[s.Name] = map[string][2]string{}
		for _, it := range s.Items {
			got[s.Name][it.Item] = [2]string{it.Units.RatString(), it.Cost.RatString()}
		}
	}
	// 3 tortellas between two names: 3/2 each, at 8000 piasters.
	if got["amged"]["crispy zinger tortella"] != [2]string{"3/2", "12000"} {
		t.Fatalf("amged: %v", got["amged"])
	}
	if got["islam"]["crispy zinger tortella"] != [2]string{"3/2", "12000"} || got["islam"]["sauce gebna"] != [2]string{"2", "2000"} {
		t.Fatalf("islam: %v", got["islam"])
	}

	// Typed prices are learned with the item names.
	p := ps.prices["Lamada"]
	if p["crispy zinger tortella"].Cmp(big.NewRat(8000, 1)) != 0 || p["sauce gebna"].Cmp(big.NewRat(1000, 1)) != 0 {
		t.Fatalf("learned prices: %v", p)
	}

	// Items survive a restart.
	h.restart()
	if it := h.b.orders[0].Shares[0].Items; len(it) == 0 || it[0].Units == nil {
		t.Fatalf("items after restart: %v", it)
	}
}

func TestSetPaidFromOutside(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(islam, list([]ItemLine{
		{Item: "crispy zinger tortella", Qty: 2, Names: names("amged", "islam")},
	}))
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	h.say(islam, &Interpretation{Intent: IntentSetPrices, Confident: true, Total: 170, Delivery: 10, Prices: []Price{{1, 80}}})
	o := h.b.orders[0]
	var amged, own *Share
	for _, s := range o.Shares {
		if s.Name == "amged" {
			amged = s
		} else {
			own = s
		}
	}
	ctx := context.Background()

	if paid, err := h.b.SetPaid(ctx, o.ID, amged.Key, true, "OrderQ"); err != nil || !paid || !amged.Paid {
		t.Fatalf("paid %v, err %v", paid, err)
	}
	if !strings.Contains(h.msg.edits[o.SplitMsgID], "✓ amged") {
		t.Fatalf("split not updated:\n%s", h.msg.edits[o.SplitMsgID])
	}
	// The initiator's share stays paid.
	if paid, err := h.b.SetPaid(ctx, o.ID, own.Key, false, "OrderQ"); err != nil || !paid || !own.Paid {
		t.Fatalf("initiator: paid %v, err %v", paid, err)
	}
	if _, err := h.b.SetPaid(ctx, o.ID, "n:nobody", true, "OrderQ"); err == nil {
		t.Fatal("unknown share marked")
	}
	if _, err := h.b.SetPaid(ctx, o.ID+1, amged.Key, true, "OrderQ"); err == nil {
		t.Fatal("unknown order marked")
	}
	// Saved: it survives a restart.
	h.restart()
	for _, s := range h.b.orders[0].Shares {
		if s.Name == "amged" && !s.Paid {
			t.Fatal("payment lost on restart")
		}
	}
}
