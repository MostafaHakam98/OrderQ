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

// An invitation to people ("Had 3ayz costa?") read as opening an order,
// without a mention, opens nothing and shows nothing.
func TestOpenWithoutMentionIgnored(t *testing.T) {
	h := newHarness(t)
	h.open(ali) // an active order, so the chatter filter lets the message through
	id := h.say(islam, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"},
		text("Had 3ayz costa ?"))
	if h.msg.reactions[id] != "" || len(h.b.orders) != 1 {
		t.Fatalf("reaction %q, %d orders", h.msg.reactions[id], len(h.b.orders))
	}
}

// A list for an order closed long ago is about another order the bot didn't
// see: no "already closed".
func TestListForStaleClosedOrderIgnored(t *testing.T) {
	h := newHarness(t)
	h.open(ali)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: OpAdd, Item: "pepsi"}}})
	h.say(ali, nil, text("🔒"))
	h.now = h.now.Add(2 * time.Hour)
	id := h.say(islam, list([]ItemLine{{Item: "flat white", Qty: 1, Names: names("ouf")}}), text("1x Flat white double (ouf)"))
	if h.msg.reactions[id] != "" {
		t.Fatalf("reaction %q", h.msg.reactions[id])
	}
	// Soon after closing, it is still said.
	h = newHarness(t)
	h.open(omar)
	h.say(omar, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: OpAdd, Item: "koshary", Names: names("ali")}}})
	h.say(omar, nil, text("🔒"))
	h.now = h.now.Add(lateEdits + time.Minute)
	id = h.say(islam, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: OpAdd, Item: "rice"}}}, text("add 1 rice"))
	if h.msg.reactions[id] != ReactHuh {
		t.Fatalf("recent: reaction %q", h.msg.reactions[id])
	}
}

// Some models read a single unknown list line as an "add" change.
func TestListLineReadAsAdd(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as aloush: Gad\n2x foul ma5sos(aloush, yasser)", nil)
	h.llm.next = append(h.llm.next, Interpretation{Intent: IntentOrderChanges, Confident: true,
		Ops: []Op{{Op: OpAdd, Item: "foul homos", Qty: 1, Names: names("hussein")}}})
	id := h.sayAs("as hussein: Gad\n2x foul ma5sos(aloush, yasser)\n1x foul homos(hussein)", nil)
	if h.msg.reactions[id] != ReactOK || len(h.b.orders[0].combined()) != 2 {
		t.Fatalf("reaction %q, lines %d", h.msg.reactions[id], len(h.b.orders[0].combined()))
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

// Each order with someone owing gets its own payment reminder. A 👍 on one
// marks the reactor's shares of that order paid (not of the other order);
// removing it unmarks them.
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
	sent := h.msg.sent[len(h.msg.sent)-2:]
	remLamada, remCosta := sent[0], sent[1]
	wantLamada := `Payment reminder: Lamada
• Omar: 50.00
• Marven Fawzy: 50.00

Transfer to @islam_a
React 👍 here after you pay.`
	wantCosta := `Payment reminder: Costa
• Omar: 60.00
• Marven Fawzy: 60.00

Transfer to Ali
React 👍 here after you pay.`
	if remLamada.text != wantLamada || remCosta.text != wantCosta {
		t.Fatalf("reminders:\n%s\n---\n%s", remLamada.text, remCosta.text)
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

	// Omar's 👍 on the Lamada reminder pays his Lamada share only.
	h.react(omar, remLamada.id, ReactOK)
	if !paid(lamada, omar) || paid(costa, omar) || paid(lamada, marv) {
		t.Fatal("omar's 👍 should pay exactly his Lamada share")
	}
	if _, edited := h.msg.edits[lamada.SplitMsgID]; edited {
		t.Fatal("a payment edited the split message")
	}

	// Removing it unmarks it.
	h.b.HandleReaction(context.Background(), Reaction{ChatID: "g", MsgID: remLamada.id, From: omar, Emoji: ReactOK, Added: false})
	if paid(lamada, omar) {
		t.Fatal("removing the 👍 didn't unmark")
	}

	// A newer reminder doesn't stop the older one from working, and it
	// survives a restart.
	h.b.remindChat(context.Background(), "g")
	h.restart()
	h.react(marv, remCosta.id, ReactOK)
	lamada, costa = h.b.orders[0], h.b.orders[1]
	if !paid(costa, marv) || paid(lamada, marv) || paid(costa, omar) {
		t.Fatal("older reminder didn't work after a restart")
	}
}
