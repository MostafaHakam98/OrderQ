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

// A closed order nobody splits is kept a week from opening, and records
// when it closed.
func TestClosedOrderKeptAWeek(t *testing.T) {
	h := newHarness(t)
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})
	o := h.b.orders[0]
	if o.Status != StatusClosed || !o.ClosedAt.Equal(h.now) {
		t.Fatalf("status %s, closed at %v", o.Status, o.ClosedAt)
	}
	h.now = o.CreatedAt.Add(7*24*time.Hour - time.Minute)
	h.b.Tick(context.Background())
	if len(h.b.orders) != 1 {
		t.Fatal("deleted before a week")
	}
	h.now = h.now.Add(time.Minute)
	h.b.Tick(context.Background())
	if stored, _ := h.st.LoadOrders(); len(h.b.orders) != 0 || len(stored) != 0 {
		t.Fatal("closed order kept past a week")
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

// A payment reminder lists, per person, everything they owe. Their 👍 on it
// marks all of it paid; removing it unmarks it; other people's 👍 marks only
// their own shares.
func TestReminderReactionPaysEverythingListed(t *testing.T) {
	h := newHarness(t)
	split := func(initiator Member, restaurant string, total float64) *Order {
		h.say(initiator, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: restaurant}, mention)
		h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
		h.say(marv, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "water"}}})
		h.say(initiator, &Interpretation{Intent: IntentClose, Confident: true})
		h.say(initiator, &Interpretation{Intent: IntentSetTotal, Confident: true, Prices: []Price{{1, total / 2}, {2, total / 2}}, Total: total})
		o := h.b.orders[len(h.b.orders)-1]
		if o.Status != StatusSplit {
			t.Fatalf("%s not split", restaurant)
		}
		return o
	}
	lamada := split(islam, "Lamada", 100)
	costa := split(ali, "Costa", 120)

	h.b.remindChat(context.Background(), "g")
	rem := h.msg.sent[len(h.msg.sent)-1]
	want := `Payment reminder

Omar:
• 50.00 to @islam_a (Lamada)
• 60.00 to Ali (Costa)

Marven Fawzy:
• 50.00 to @islam_a (Lamada)
• 60.00 to Ali (Costa)

React 👍 here after you pay: it marks everything under your name as paid.`
	if rem.text != want {
		t.Fatalf("reminder:\n%s", rem.text)
	}
	paid := func(o *Order, m Member) bool {
		for _, s := range o.Shares {
			if s.AccountID == m.ID {
				return s.Paid
			}
		}
		t.Fatalf("no share for %s", m.Name)
		return false
	}

	// Omar's 👍 on the reminder pays both his shares, and both splits show it.
	h.react(omar, rem.id, ReactOK)
	if !paid(lamada, omar) || !paid(costa, omar) || paid(lamada, marv) || paid(costa, marv) {
		t.Fatal("omar's 👍 should pay exactly his two shares")
	}
	if !strings.Contains(h.msg.edits[lamada.SplitMsgID], "✓ Omar") || !strings.Contains(h.msg.edits[costa.SplitMsgID], "✓ Omar") {
		t.Fatal("split messages not updated")
	}

	// Removing it unmarks both.
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: rem.id, From: omar, Emoji: ReactOK, Added: false})
	if paid(lamada, omar) || paid(costa, omar) {
		t.Fatal("removing the 👍 didn't unmark")
	}

	// A newer reminder doesn't stop the older one from working, and it
	// survives a restart.
	h.b.remindChat(context.Background(), "g")
	b, err := New(Config{Chat: h.msg, Model: h.llm, Store: h.st, BotUsername: "orderbot", Location: h.b.loc,
		Now: func() time.Time { return h.now }, Rand: h.b.rnd})
	if err != nil {
		t.Fatal(err)
	}
	h.b = b
	h.react(marv, rem.id, ReactOK)
	lamada, costa = h.b.orders[0], h.b.orders[1]
	if !paid(lamada, marv) || !paid(costa, marv) || paid(lamada, omar) {
		t.Fatal("older reminder didn't work after a restart")
	}
}
