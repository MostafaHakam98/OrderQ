package api

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The Abo Youness order from the real group: a header with "in 10 mins (1 pm)"
// reposted by everyone, people adding after the cutoff, and the initiator
// closing it with 🔒🔒.
func TestSoftCutoffAndCloseWords(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	loc := h.b.loc
	h.now = time.Date(2026, 11, 15, 13, 6, 0, 0, loc)
	const head = "Ordering abo youness in 10 mins (1 pm)\n"

	id := h.sayAs("as yasser: "+head+"1/3 chicken breast (yasser)", nil)
	o := h.b.orders[0]
	if h.msg.reactions[id] != ReactOK || o.Restaurant != "abo youness" || !o.ClosesAt.Equal(h.now.Add(10*time.Minute)) {
		t.Fatalf("open: %q %q closes %s", h.msg.reactions[id], o.Restaurant, o.ClosesAt)
	}

	// 13:28, past the cutoff: Nabil's repost is still taken, and its "in 10
	// mins" doesn't move the cutoff.
	h.now = time.Date(2026, 11, 15, 13, 28, 0, 0, loc)
	h.b.Tick(context.Background())
	id = h.sayAs("as nabil: "+head+"2* 1/3 chicken breast (yasser,nabil)", nil)
	if o.Status != StatusOpen || h.msg.reactions[id] != ReactOK || !o.ClosesAt.Equal(time.Date(2026, 11, 15, 13, 16, 0, 0, loc)) {
		t.Fatalf("late add: %s %q closes %s", o.Status, h.msg.reactions[id], o.ClosesAt)
	}

	// Someone else's 🔒 doesn't close it; Yasser's does.
	h.sayAs("as nabil: 🔒", nil)
	if o.Status != StatusOpen {
		t.Fatal("closed by someone who didn't start it")
	}
	h.sayAs("as yasser: 🔒🔒", nil)
	if o.Status != StatusClosed || len(h.llm.calls) != 1 { // the repost's line was known from the first list
		t.Fatalf("🔒🔒: %s, llm calls %d", o.Status, len(h.llm.calls))
	}
}

// Lamada and Sultan Ayub from the real group: "Cutoff 2:10" moves the cutoff,
// and a header alone opens an order.
func TestCutoffMessageAndHeaderAlone(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	loc := h.b.loc
	h.now = time.Date(2026, 11, 17, 13, 48, 0, 0, loc)
	h.sayAs("as amged: Order lamada:\n- 2x crispy zinger tortella (amged)\n- 1x twister (hossam)", nil)
	lamada := h.b.orders[0]

	h.now = time.Date(2026, 11, 17, 13, 57, 0, 0, loc)
	id := h.sayAs("as amged: Cutoff 2:10", nil)
	if h.msg.reactions[id] != ReactOK || !lamada.ClosesAt.Equal(time.Date(2026, 11, 17, 14, 10, 0, 0, loc)) {
		t.Fatalf("cutoff: %q closes %s", h.msg.reactions[id], lamada.ClosesAt)
	}

	h.now = time.Date(2026, 11, 17, 14, 15, 0, 0, loc)
	id = h.sayAs("as hossam: Order sultan ayoub cutoff 2:30", nil)
	if len(h.b.orders) != 2 || h.msg.reactions[id] != ReactOK {
		t.Fatalf("header alone: %d orders, %q", len(h.b.orders), h.msg.reactions[id])
	}
	sultan := h.b.orders[1]
	if sultan.Restaurant != "sultan ayoub" || !sultan.ClosesAt.Equal(time.Date(2026, 11, 17, 14, 30, 0, 0, loc)) || len(sultan.Lines) != 0 {
		t.Fatalf("sultan: %+v", sultan)
	}

	// Two open orders: "Ha order now" closes the sender's own.
	h.sayAs("as hossam: Ha order now", nil)
	if sultan.Status != StatusOpen || lamada.Status != StatusOpen {
		t.Fatal("an empty order was closed")
	}
	h.sayAs("as amged: Ha order now", nil)
	if lamada.Status != StatusClosed || sultan.Status != StatusOpen || len(h.llm.calls) != 1 {
		t.Fatalf("close: lamada %s, sultan %s, llm calls %d", lamada.Status, sultan.Status, len(h.llm.calls))
	}

	// The grace after the cutoff, then the empty order is cancelled.
	h.now = time.Date(2026, 11, 17, 15, 0, 0, 0, loc)
	h.b.Tick(context.Background())
	if sultan.Status != StatusCancelled {
		t.Fatalf("sultan after the grace: %s", sultan.Status)
	}
}

// The Gad list from the real group: a header that is only the restaurant.
func TestBareNameHeader(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as aloush: Gad\n2x foul ma5sos(aloush, yasser)\n1x gebna mashweya (aloush)\n1x Mix(yasser)", nil)
	h.sayAs("as hussein: Gad\n2x foul ma5sos(aloush, yasser)\n2x gebna mashweya (aloush,hussein)\n1x Mix(yasser)\n1x foul homos(hussein)", nil)
	if len(h.b.orders) != 1 || h.b.orders[0].Restaurant != "Gad" || len(h.b.orders[0].combined()) != 4 {
		t.Fatalf("orders: %d, %+v", len(h.b.orders), h.b.orders)
	}
}

// Baraka from the real group: Hakam says "Ha order now", then posts the final
// list; David's "Wait" and correction a minute later still count; later
// changes from others don't.
func TestFinalListAfterClosing(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as hakam: Order baraka:\n- 1x 3 strips (hakam)\n- 1x ranch sauce (hussein)", nil)
	o := h.b.orders[0]
	h.sayAs("as hakam: Ha order now", nil)
	if o.Status != StatusClosed {
		t.Fatalf("not closed: %s", o.Status)
	}
	summary := o.SummaryMsgID

	h.now = h.now.Add(time.Minute)
	id := h.sayAs("as hakam: Order baraka:\n- 1x 3 strips spicy (hakam)\n- 1x ranch sauce (hussein)\n- 2x 3eish", nil)
	if h.msg.reactions[id] != ReactOK || len(o.combined()) != 3 || !strings.Contains(h.msg.edits[summary], "3eish") {
		t.Fatalf("final list: %q, %d lines, summary:\n%s", h.msg.reactions[id], len(o.combined()), h.msg.edits[summary])
	}
	id = h.sayAs("as david: Order baraka:\n- 1x 3 strips spicy (hakam)\n- 1x ranch sauce (hussein)\n- 2x 3eish\n- 1x 3 strips (david)", nil)
	if h.msg.reactions[id] == ReactHuh || len(o.combined()) != 4 {
		t.Fatalf("david a minute later: %q, %d lines", h.msg.reactions[id], len(o.combined()))
	}

	// An hour later, not even Hakam: his next list is for something else.
	h.now = h.now.Add(time.Hour)
	id = h.sayAs("as hakam: Order baraka:\n- 1x 3 strips spicy (hakam)", nil)
	if len(o.combined()) != 4 {
		t.Fatalf("hakam an hour later: %d lines", len(o.combined()))
	}
	h.now = h.now.Add(-time.Hour)

	h.now = h.now.Add(lateEdits)
	id = h.sayAs("as omar: Order baraka:\n- 1x 3 strips spicy (hakam)\n- 1x ranch sauce (hussein)\n- 2x 3eish\n- 1x 3 strips (david)\n- 1x fattah (omar)", nil)
	if h.msg.reactions[id] != ReactHuh || len(o.combined()) != 4 {
		t.Fatalf("omar later: %q, %d lines", h.msg.reactions[id], len(o.combined()))
	}
}

// A receipt from another restaurant, sent by someone who is in an order, is
// ignored without a word.
func TestReceiptFromAnotherRestaurant(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as yasser: Ordering abo youness in 10 mins (1 pm)\n1x 1/3 chicken breast (yasser)\n1x rice (omar)", nil)
	h.sayAs("as yasser: 🔒🔒", nil)
	sent := len(h.msg.sent)
	h.llm.receipt = Receipt{IsReceipt: true, OtherRestaurant: true}
	id := h.sayAs("as yasser: ", nil, func(m *Message) { m.ImageID = "jpeg" })
	if h.msg.reactions[id] != "" || len(h.msg.sent) != sent || h.b.orders[0].Status != StatusClosed {
		t.Fatalf("reaction %q, sent %d", h.msg.reactions[id], len(h.msg.sent)-sent)
	}
}

// Lamada from the real group: Marven writes his own name wrong, and David's
// repost fixes it. That is one line for two people, not a new one.
func TestNameTypoFixedInRepost(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as amged: Order lamada:\n- 2x crispy zinger tortella (amged)", nil)
	h.sayAs("as marven: Order lamada:\n- 2x crispy zinger tortella (amged)\n- 1x crispy zinger fino large (Marevn)", nil)
	id := h.sayAs("as david: Order lamada:\n- 2x crispy zinger tortella (amged)\n- 2x crispy zinger fino large (Marven, david)", nil)
	o := h.b.orders[0]
	if h.msg.reactions[id] != ReactOK || len(o.Lines) != 2 || o.Lines[1].Qty != 2 {
		t.Fatalf("reaction %q, lines %+v", h.msg.reactions[id], o.combined())
	}
}
