package api

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The real Costa lists from the group chat, as successive reposts.
var costaLists = []string{
	"Costa Order Cuttoff 9:20:\n\n- 2x cappuccino massimo skimmed. (Hakam, Ouf)\n- ⁠1x cappuccino M (jumana)",
	"Costa Order Cuttoff 9:20:\n\n- 2x cappuccino massimo skimmed. (Hakam, Ouf)\n- ⁠1x cappuccino M (jumana)\n- ⁠1x cappuccino massimo (coconut milk) (yasmina)\n- ⁠1x pan swiss labnah zaatar (yasmina)",
	"Costa Order Cuttoff 9:20:\n\n- 2x cappuccino massimo skimmed. (Hakam, Ouf)\n- ⁠1x cappuccino M (jumana)\n- ⁠1x cappuccino massimo (coconut milk) (yasmina)\n- ⁠1x pan swiss labnah zaatar (yasmina)\n- ⁠1x flat white coconut milk (menna)",
	costa5,
}

// fakeListReader acts like the LLM reading list lines: "2x item (names)",
// where a name may carry its count ("Aloush 2"). It shares no code with the
// bot's own list parser, so it can't hide a mistake there.
func fakeListReader(c Context) Interpretation {
	line := regexp.MustCompile(`^[-•\s\x{2060}]*(?:(\d+)\s*[x×*]\s*)?(.*?)[\s.]*(?:\(([^()]*)\))?[\s.]*$`)
	in := Interpretation{Intent: IntentOrderList, Confident: true}
	for _, raw := range strings.Split(c.Message, "\n")[1:] {
		m := line.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil || m[2] == "" {
			continue
		}
		l := ItemLine{Qty: 1, Item: m[2]}
		if m[1] != "" {
			l.Qty, _ = strconv.Atoi(m[1])
		}
		for _, n := range strings.Split(m[3], ",") {
			if f := strings.Fields(n); len(f) > 0 {
				nq := NameQty{Name: strings.Join(f, " ")}
				if q, err := strconv.Atoi(f[len(f)-1]); err == nil && len(f) > 1 {
					nq = NameQty{Name: strings.Join(f[:len(f)-1], " "), Qty: q}
				}
				l.Names = append(l.Names, nq)
			}
		}
		in.Lines = append(in.Lines, l)
	}
	return in
}

// The receipt from the photo: 8 lines, 9 items, subtotal 1066.
func costaReceipt() Receipt {
	return Receipt{
		IsReceipt: true,
		Items: []ReceiptItem{
			{"Cappuccino", "Massimo, Skimmed Milk, Regular", 2, 230},
			{"Cappuccino", "Medio, Full Cream Milk, Regular", 1, 105},
			{"Cappuccino", "Massimo, Coconut Milk, Regular", 1, 157},
			{"Pan Swiss Labnah Zaatar & Olives", "", 1, 95},
			{"Cappuccino", "Massimo, Skimmed Milk, Regular", 1, 115},
			{"Cappuccino", "Medio, Coconut Milk, Regular", 1, 147},
			{"Classic Corto", "Full Cream Milk, Regular", 1, 70},
			{"Cappuccino", "Medio, Almond Milk, Regular", 1, 147},
		},
		Subtotal: 1066,
		Fees: []Fee{
			{"Delivery fee", "delivery", 25.99},
			{"Service fee", "service", 29.99},
			{"Rider tip", "tip", 10},
		},
		Total: 1131.98,
		Candidates: []Candidate{
			{1, 1, true}, {1, 5, true}, // 3x massimo skimmed over two receipt lines
			{2, 2, true},
			{3, 3, true},
			{4, 4, true},
			{5, 6, false}, // flat white was replaced: matched by elimination
			{6, 7, true},
			{7, 8, true},
		},
	}
}

func TestCostaFlowLearnsFromReceipt(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	loc := h.b.loc
	h.now = time.Date(2026, 12, 3, 8, 45, 0, 0, loc)
	post := func(text string) string { return h.sayAs(text, nil) }

	posters := []string{"hakam", "yasmina", "menna", "heba"}
	for i, l := range costaLists {
		id := post("as " + posters[i] + ": " + l)
		if r := h.msg.reactions[id]; r != ReactOK {
			t.Fatalf("list %d: reaction %q (%s)", i+1, r, h.why(id))
		}
	}
	if len(h.b.orders) != 1 {
		t.Fatalf("%d orders", len(h.b.orders))
	}
	o := h.b.orders[0]
	if o.Restaurant != "Costa" || o.InitiatorName != "hakam" || !o.ClosesAt.Equal(time.Date(2026, 12, 3, 9, 20, 0, 0, loc)) {
		t.Fatalf("order: %s by %s closes %s", o.Restaurant, o.InitiatorName, o.ClosesAt)
	}
	// Only new lines ever reached the Model: 2 + 2 + 1 + 2 = 7 lines in 4 calls.
	sent := 0
	for _, c := range h.llm.calls {
		sent += strings.Count(c.Message, "\n") - 1
	}
	if len(h.llm.calls) != 4 || sent != 7 {
		t.Fatalf("LLM calls %d with %d lines", len(h.llm.calls), sent)
	}
	lines := o.combined()
	if len(lines) != 7 || lines[0].Qty != 3 || len(lines[0].Names) != 3 {
		t.Fatalf("combined: %+v", lines[0])
	}

	// Chatter during the order doesn't reach the LLM.
	post("as jumana: good morning everyone")
	if len(h.llm.calls) != 4 {
		t.Fatal("chatter went to the LLM")
	}

	// Hakam doesn't close it: it closes by itself, closeGrace after the 9:20 cutoff.
	h.now = time.Date(2026, 12, 3, 9, 50, 0, 0, loc)
	h.b.Tick(context.Background())
	if o.Status != StatusClosed {
		t.Fatal("not closed at the cutoff")
	}

	// Yasmina sends the receipt photo.
	h.llm.receipt = costaReceipt()
	id := h.sayAs("as yasmina: here's the receipt", nil, func(m *Message) { m.ImageID = "jpeg" })
	if r := h.msg.reactions[id]; r != ReactOK {
		t.Fatalf("receipt: %q %s", r, h.why(id))
	}
	if o.Status != StatusSplit || o.Total != 113198 || o.Delivery != 3599 {
		t.Fatalf("status %s total %d delivery %d", o.Status, o.Total, o.Delivery)
	}
	var sum int64
	for _, s := range o.Shares {
		sum += s.Amount
	}
	if sum != 113198 || len(o.Shares) != 8 {
		t.Fatalf("%d shares adding up to %d", len(o.Shares), sum)
	}
	split := h.msg.sent[len(h.msg.sent)-1].text
	if !strings.Contains(split, "flat white coconut milk (menna) was charged as Cappuccino (Medio, Coconut Milk, Regular)") {
		t.Fatalf("substitution not noted:\n%s", split)
	}

	// Learned: official names and phrases, but not the flat white.
	aliases := h.b.menu("Costa").aliases
	if aliases["cappuccino m"] != "Cappuccino (Medio, Full Cream Milk, Regular)" ||
		aliases["corto"] != "Classic Corto (Full Cream Milk, Regular)" ||
		aliases["cappuccino massimo skimmed"] != "Cappuccino (Massimo, Skimmed Milk, Regular)" {
		t.Fatalf("aliases: %v", aliases)
	}
	for k := range aliases {
		if strings.Contains(k, "flat white") {
			t.Fatalf("learned a substitution: %v", aliases)
		}
	}

	// Next day: the same phrases need no LLM, and lines use official names.
	h.now = time.Date(2026, 12, 4, 8, 50, 0, 0, loc)
	calls := len(h.llm.calls)
	post("as ouf: Costa order cutoff 9:15\n- 1x cappuccino M (ouf)\n- 2x corto (peter, nada)\n- 1x pan swiss labnah zaatar (jumana)")
	if len(h.llm.calls) != calls {
		t.Fatalf("known lines went to the LLM: %q", h.llm.calls[len(h.llm.calls)-1].Message)
	}
	o2 := h.b.orders[len(h.b.orders)-1]
	if o2 == o || o2.Lines[0].Item != "Cappuccino (Medio, Full Cream Milk, Regular)" || o2.Lines[1].Qty != 2 {
		t.Fatalf("next day: %+v", o2.Lines[0])
	}
	// The flat white is still unknown, so only it goes to the LLM.
	post("as ouf: Costa order cutoff 9:15\n- 1x cappuccino M (ouf)\n- 2x corto (peter, nada)\n- 1x pan swiss labnah zaatar (jumana)\n- 1x flat white coconut milk (menna)")
	if len(h.llm.calls) != calls+1 || !strings.Contains(h.llm.calls[calls].Message, "flat white") ||
		strings.Contains(h.llm.calls[calls].Message, "corto") {
		t.Fatalf("calls: %d", len(h.llm.calls)-calls)
	}
}

func TestReceiptMismatchTeachesNothing(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.say(islam, nil, func(m *Message) { m.Text = costaLists[0] })
	o := h.b.orders[0]
	h.say(islam, &Interpretation{Intent: IntentClose, Confident: true})

	r := costaReceipt()                         // has 9 items; this order has only 3 (2x massimo skimmed, 1x cappuccino M)
	r.Candidates = []Candidate{r.Candidates[0]} // and the cappuccino M isn't found
	h.llm.receipt = r
	id := h.say(islam, nil, func(m *Message) { m.ImageID = "jpeg" })
	if h.msg.reactions[id] != ReactHuh || o.Status != StatusClosed || len(o.Lines) != 2 {
		t.Fatal("mismatched receipt was applied")
	}
	if why := h.why(id); !strings.Contains(why, "In the order but not on the receipt:\n- 1x cappuccino") {
		t.Fatalf("reason: %s", why)
	}
	if aliases := h.b.menu("Costa").aliases; len(aliases) != 0 {
		t.Fatalf("learned from a mismatch: %v", aliases)
	}

	// A photo from someone not in any order is ignored.
	id = h.say(Member{ID: "77", Name: "Stranger"}, nil, func(m *Message) { m.ImageID = "jpeg" })
	if _, reacted := h.msg.reactions[id]; reacted || h.llm.receipts != 1 {
		t.Fatal("stranger's photo was processed")
	}
}

// Costa on 22/11 in the real group: the receipt has everything written in the
// chat, plus what the person ordering got without writing it. That is put on
// them, and the split says so.
func TestReceiptItemsNotInTheChat(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.say(islam, nil, func(m *Message) { m.Text = costaLists[0] })
	o := h.b.orders[0]
	h.say(islam, nil, text("🔒"))

	r := costaReceipt()
	r.Candidates = []Candidate{r.Candidates[0], r.Candidates[2]} // the chat's 2 lines; 6 more items on the receipt
	h.llm.receipt = r
	id := h.say(ali, nil, func(m *Message) { m.ImageID = "jpeg"; m.ReplyToMsgID = o.StartMsgID })
	if h.msg.reactions[id] != ReactOK || o.Status != StatusSplit {
		t.Fatalf("receipt: %q %s %s", h.msg.reactions[id], o.Status, h.why(id))
	}
	split := h.msg.sent[len(h.msg.sent)-1].text
	if !strings.Contains(split, "Not in the chat, put on Islam Ahmed:\n- 1x Cappuccino (Massimo, Coconut Milk, Regular)") ||
		!strings.Contains(split, "Classic Corto") {
		t.Fatalf("split:\n%s", split)
	}
	var total int64
	for _, s := range o.Shares {
		total += s.Amount
	}
	if total != o.Total {
		t.Fatalf("shares add up to %d, total %d", total, o.Total)
	}
}

func TestDefaultCutoff(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	// Opened by mention without a time: closes 30 minutes later by default.
	h.open(islam)
	h.say(ali, &Interpretation{Intent: IntentOrderChanges, Confident: true, Ops: []Op{{Op: "add", Item: "pepsi"}}})
	// A header without a cutoff, for another restaurant, 10 minutes later.
	h.now = h.now.Add(10 * time.Minute)
	h.say(omar, nil, func(m *Message) { m.Text = "Koshary order:\n- 1x koshary kebir (omar)\n- 1x rice (ali)" })
	lamada, koshary := h.b.orders[0], h.b.orders[1]

	h.now = h.now.Add(19*time.Minute + 59*time.Second + closeGrace)
	h.b.Tick(context.Background())
	if lamada.Status != StatusOpen {
		t.Fatal("closed before 30 minutes and the grace")
	}
	h.now = h.now.Add(time.Second)
	h.b.Tick(context.Background())
	if lamada.Status != StatusClosed || koshary.Status != StatusOpen {
		t.Fatalf("at 30 min: lamada %s, koshary %s", lamada.Status, koshary.Status)
	}
	h.now = h.now.Add(10 * time.Minute)
	h.b.Tick(context.Background())
	if koshary.Status != StatusClosed {
		t.Fatal("header order without cutoff didn't close after 30 minutes")
	}

	// The default is configurable, and an empty order is cancelled instead.
	h.b.defaultCutoff = 45 * time.Minute
	h.say(ali, &Interpretation{Intent: IntentOpenOrder, Confident: true, Restaurant: "Costa"}, mention)
	costa := h.b.orders[2]
	h.now = h.now.Add(44*time.Minute + closeGrace)
	h.b.Tick(context.Background())
	if costa.Status != StatusOpen {
		t.Fatal("ignored the configured default")
	}
	h.now = h.now.Add(time.Minute)
	h.b.Tick(context.Background())
	if costa.Status != StatusCancelled {
		t.Fatalf("empty order: %s", costa.Status)
	}
}
