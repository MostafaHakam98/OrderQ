package orderq

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"orderbot/api"
	"orderbot/store"
)

func TestRowsOf(t *testing.T) {
	sh := &api.Share{Amount: 30000, Items: []*api.ShareItem{
		{Item: "pizza", Units: big.NewRat(1, 2), Cost: big.NewRat(7500, 1)},
		{Item: "latte", Units: big.NewRat(3, 1), Cost: big.NewRat(10000, 1)}, // 3 for 100 EGP
		{Item: "water", Units: big.NewRat(2, 1), Cost: big.NewRat(1000, 1)},
		{Item: "free bread", Units: big.NewRat(1, 1), Cost: new(big.Rat)},
	}}
	got := fmt.Sprint(rowsOf(sh))
	if want := "[{pizza (1/2) 1 7500} {latte (×3) 1 10000} {water 2 500}]"; got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	if got := fmt.Sprint(rowsOf(&api.Share{Amount: 4250})); got != "[{Share 1 4250}]" {
		t.Fatalf("share without items: %s", got)
	}
	if round(big.NewRat(10000, 3)) != 3333 || round(big.NewRat(5, 2)) != 3 || decimal(-1205) != "-12.05" {
		t.Fatal("round/decimal")
	}
}

func TestSamePhone(t *testing.T) {
	for _, c := range []struct {
		chat, profile string
		same          bool
	}{
		{"201001234567", "201001234567", true},
		{"201001234567", "+20 100 123 4567", true},
		{"201001234567", "0020-100-123-4567", true},
		{"201001234567", "0100 123 4567", true}, // national
		{"201001234567", "01001234568", false},
		{"201001234567", "1234567", false}, // too short to tell
		{"201001234567", "", false},
		{"", "0100 123 4567", false},
		{"201001234567", "301001234567", false},
	} {
		if got := samePhone(c.chat, c.profile); got != c.same {
			t.Errorf("samePhone(%q, %q) = %v", c.chat, c.profile, got)
		}
	}
}

// fakePhones knows the numbers of some accounts.
type fakePhones map[string]string

func (f fakePhones) Phone(_ context.Context, account string) (string, error) { return f[account], nil }

// fakeBot plays the bot for payments read back: it marks the share like
// api.Service.SetPaid (keeping the initiator's paid) and saves the order.
type fakeBot struct {
	order *api.Order
	id    int64
	save  func()
	calls []string
}

func (f *fakeBot) SetPaid(_ context.Context, orderID int64, key string, paid bool, via string) (bool, error) {
	f.calls = append(f.calls, fmt.Sprintf("%s=%v", key, paid))
	for _, sh := range f.order.Shares {
		if orderID == f.id && sh.Key == key {
			if sh.AccountID != f.order.InitiatorID {
				sh.Paid = paid
				f.save()
			}
			return sh.Paid, nil
		}
	}
	return false, fmt.Errorf("no share %s", key)
}

func TestUsernameHidesAccounts(t *testing.T) {
	a := username("g1", &api.Share{Key: "a:201001234567", AccountID: "201001234567"})
	b := username("g2", &api.Share{Key: "a:201001234567", AccountID: "201001234567"})
	c := username("g1", &api.Share{Key: "n:amged"})
	d := username("g2", &api.Share{Key: "n:amged"})
	if a != b || c == d || a == c || strings.Contains(a, "2010") || len(a) > 150 {
		t.Fatalf("usernames %s %s %s %s", a, b, c, d)
	}
}

// TestMirror runs against a real OrderQ: ORDERQ_TEST_URL (its API root),
// ORDERQ_TEST_USERNAME and ORDERQ_TEST_PASSWORD (an admin).
func TestMirror(t *testing.T) {
	base := os.Getenv("ORDERQ_TEST_URL")
	if base == "" {
		t.Skip("ORDERQ_TEST_URL not set")
	}
	ctx := context.Background()
	local, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	// Islam (account 1) is mostafa on OrderQ; amged's account (2) has
	// manager's number. Their profiles get those numbers for the test.
	phones := fakePhones{"1": "201001234567", "2": "201112223333"}
	cfg := Config{URL: base, Username: os.Getenv("ORDERQ_TEST_USERNAME"), Password: os.Getenv("ORDERQ_TEST_PASSWORD"), Phones: phones}
	s, err := New(local, cfg)
	if err != nil {
		t.Fatal(err)
	}
	setPhone := func(username, phone string) (id int64, was string) {
		t.Helper()
		if err := s.loadUsers(ctx); err != nil {
			t.Fatal(err)
		}
		id = s.users[username]
		var u struct {
			Phone string `json:"phone"`
		}
		if err := s.c.do(ctx, http.MethodGet, fmt.Sprintf("/users/%d/", id), nil, &u); err != nil {
			t.Fatal(err)
		}
		// OrderQ's PATCH of a user is a full update: username is required.
		if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/users/%d/", id), map[string]string{"username": username, "phone": phone}, nil); err != nil {
			t.Fatal(err)
		}
		return id, u.Phone
	}
	mostafa, was := setPhone("mostafa", "0100 123 4567")
	t.Cleanup(func() { setPhone("mostafa", was) })
	pass := func() {
		t.Helper()
		if !s.pass(ctx) {
			t.Fatal("mirror pass failed (see log)")
		}
	}
	type payment struct {
		User   int64   `json:"user"`
		Amount float64 `json:"amount"`
		IsPaid bool    `json:"is_paid"`
	}
	type remote struct {
		Status         string `json:"status"`
		RestaurantName string `json:"restaurant_name"`
		Items          []struct {
			ItemName  string `json:"item_name"`
			Quantity  int    `json:"quantity"`
			UnitPrice string `json:"unit_price"`
			UserName  string `json:"user_name"`
		} `json:"items"`
		Payments  []payment `json:"payments"`
		TotalCost float64   `json:"total_cost"`
		IsPrivate bool      `json:"is_private"`
	}
	get := func(id int64) (remote, error) {
		var r remote
		err := s.c.do(ctx, http.MethodGet, fmt.Sprintf("/orders/%d/", id), nil, &r)
		return r, err
	}
	restaurant := fmt.Sprintf("Lamada test %d", time.Now().UnixNano())
	save := func(id int64, o *api.Order) int64 {
		t.Helper()
		data, _ := json.Marshal(o)
		id, err := s.SaveOrder(id, o.ChatID, o.CreatedAt, data)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	// Open: an empty OPEN order.
	o := &api.Order{ChatID: "g", Restaurant: restaurant, InitiatorID: "1", InitiatorName: "Islam", Status: api.StatusOpen,
		CreatedAt: time.Now(), ClosesAt: time.Now().Add(30 * time.Minute)}
	id := save(0, o)
	pass()
	first := s.sent[id].Remote
	r, err := get(first)
	if err != nil || r.Status != "OPEN" || r.RestaurantName != restaurant || !r.IsPrivate || len(r.Items) != 0 {
		t.Fatalf("open: %+v %v", r, err)
	}

	// Split: 3 tortellas at 80 between amged and islam, 2 sauces (10 each)
	// for Islam; total 300 with 20 delivery.
	o.Status, o.Total, o.Delivery = api.StatusSplit, 30000, 2000
	o.Shares = []*api.Share{
		{Key: "a:1", Name: "Islam", AccountID: "1", Amount: 18320, Paid: true, Items: []*api.ShareItem{
			{Item: "crispy zinger tortella", Units: big.NewRat(3, 2), Cost: big.NewRat(12000, 1)},
			{Item: "sauce gebna", Units: big.NewRat(2, 1), Cost: big.NewRat(2000, 1)}}},
		{Key: "n:amged", Name: "amged", Amount: 11680, Items: []*api.ShareItem{
			{Item: "crispy zinger tortella", Units: big.NewRat(3, 2), Cost: big.NewRat(12000, 1)}}},
	}
	save(id, o)
	s.LearnPrices(restaurant, map[string]*big.Rat{"crispy zinger tortella": big.NewRat(8000, 1), "sauce gebna": big.NewRat(1000, 1)})
	pass()
	if s.sent[id].Remote != first {
		t.Fatal("split made a new OrderQ order instead of filling the open one")
	}
	r, _ = get(first)
	if r.Status != "ORDERED" || len(r.Items) != 3 || len(r.Payments) != 2 || r.TotalCost != 300 {
		t.Fatalf("split: %+v", r)
	}
	paid := map[float64]bool{}
	for _, p := range r.Payments {
		paid[p.Amount] = p.IsPaid
	}
	if len(paid) != 2 || !paid[183.2] || paid[116.8] {
		t.Fatalf("payments: %+v", r.Payments)
	}
	// Islam's share is on mostafa's account (their number is on his
	// profile); amged has no account, so an anonymous user.
	byUser := map[string]int{}
	for _, it := range r.Items {
		u := it.UserName
		if strings.HasPrefix(u, "chat-") {
			u = "chat-"
		}
		byUser[u]++
	}
	if byUser["mostafa"] != 2 || byUser["chat-"] != 1 {
		t.Fatalf("items by user: %v", byUser)
	}
	users := map[int64]float64{}
	for _, p := range r.Payments {
		users[p.User] = p.Amount
	}
	if users[mostafa] != 183.2 {
		t.Fatalf("mostafa's payment: %+v", r.Payments)
	}

	// Learned prices are on the restaurant's menu.
	rid := s.restaurants[strings.ToLower(restaurant)]
	var menu []struct {
		Name  string `json:"name"`
		Price string `json:"price"`
	}
	if err := s.c.list(ctx, "/menu-items/", map[string][]string{"restaurant": {fmt.Sprint(rid)}}, &menu); err != nil || len(menu) != 2 {
		t.Fatalf("menu: %+v %v", menu, err)
	}
	for _, m := range menu {
		if (strings.EqualFold(m.Name, "sauce gebna") && m.Price != "10.00") || (strings.EqualFold(m.Name, "crispy zinger tortella") && m.Price != "80.00") {
			t.Fatalf("menu: %+v", menu)
		}
	}

	// OrderQ closes the order itself (it auto-closes stale ones) before
	// everyone paid: the mirror's own close later must not fail on it.
	if err := s.c.do(ctx, http.MethodPost, fmt.Sprintf("/orders/%d/close/", first), nil, nil); err != nil {
		t.Fatal(err)
	}

	// amged's payment is marked paid in OrderQ (its "mark paid" button):
	// the bot marks it in the chat, and everyone having paid, OrderQ's
	// order is CLOSED.
	bot := &fakeBot{order: o, id: id, save: func() { save(id, o) }}
	s.ReadPayments(bot)
	amgedPayment := s.sent[id].Payments[1]
	if err := s.c.do(ctx, http.MethodPost, fmt.Sprintf("/payments/%d/mark_paid/", amgedPayment), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if want := "n:amged=true"; fmt.Sprint(bot.calls) != "["+want+"]" || !o.Shares[1].Paid {
		t.Fatalf("bot told %v, amged paid %v", bot.calls, o.Shares[1].Paid)
	}
	pass()
	if r, _ = get(first); r.Status != "CLOSED" || !r.Payments[0].IsPaid || !r.Payments[1].IsPaid {
		t.Fatalf("all paid: %+v", r)
	}
	if err := s.poll(ctx); err != nil || len(bot.calls) != 1 {
		t.Fatalf("read back again: %v %v", bot.calls, err)
	}

	// The initiator's payment unmarked in OrderQ: the bot keeps it paid, and
	// OrderQ gets that back.
	islamPayment := s.sent[id].Payments[0]
	if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/payments/%d/", islamPayment), map[string]any{"is_paid": false}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.poll(ctx); err != nil {
		t.Fatal(err)
	}
	pass()
	if r, _ = get(first); !r.Payments[0].IsPaid || !r.Payments[1].IsPaid || !o.Shares[0].Paid {
		t.Fatalf("initiator unpaid: %+v", r.Payments)
	}
	o.Shares[1].Paid = false
	save(id, o)
	pass()
	if r, _ = get(first); r.Payments[0].IsPaid == r.Payments[1].IsPaid {
		t.Fatalf("unpaid: %+v", r.Payments)
	}

	// amged's share is claimed by their account, whose number manager has
	// on his profile: the order is rebuilt, with amged as manager.
	manager, wasM := setPhone("manager", "+20 111 222 3333")
	t.Cleanup(func() { setPhone("manager", wasM) })
	o.Shares[1].Key, o.Shares[1].AccountID = "a:2", "2"
	save(id, o)
	pass()
	second := s.sent[id].Remote
	if second == first {
		t.Fatal("claimed share didn't rebuild the order")
	}
	if _, err := get(first); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("old copy still there: %v", err)
	}
	if r, _ = get(second); r.Status != "ORDERED" || len(r.Payments) != 2 {
		t.Fatalf("rebuilt: %+v", r)
	}
	users = map[int64]float64{}
	for _, p := range r.Payments {
		users[p.User] = p.Amount
	}
	if users[manager] != 116.8 || users[mostafa] != 183.2 {
		t.Fatalf("rebuilt payments: %+v (manager %d, mostafa %d)", r.Payments, manager, mostafa)
	}

	// The same number on two profiles: nobody is guessed. (Islam's own
	// number is then on no profile: anonymous too.)
	setPhone("mostafa", "201112223333")
	save(id, o)
	pass()
	r, _ = get(s.sent[id].Remote)
	for _, p := range r.Payments {
		if p.User == manager || p.User == mostafa {
			t.Fatalf("ambiguous number matched: %+v", r.Payments)
		}
	}
	setPhone("mostafa", "0100 123 4567")
	save(id, o)
	pass()
	second = s.sent[id].Remote

	// A restart sends everything again but makes nothing new.
	s, err = New(local, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadOrders(); err != nil {
		t.Fatal(err)
	}
	pass()
	if s.sent[id].Remote != second {
		t.Fatal("restart made a new OrderQ order")
	}

	// Cancelled, done (only the initiator in it) and deleted orders are
	// deleted from OrderQ.
	for _, status := range []string{api.StatusCancelled, api.StatusDone} {
		c := &api.Order{ChatID: "g", Restaurant: restaurant, Status: api.StatusOpen, CreatedAt: time.Now()}
		cid := save(0, c)
		pass()
		remote := s.sent[cid].Remote
		c.Status = status
		save(cid, c)
		pass()
		if _, err := get(remote); !isStatus(err, http.StatusNotFound) || s.sent[cid] != nil {
			t.Fatalf("%s order still mirrored: %v", status, err)
		}
	}
	if err := s.DeleteOrder(id); err != nil {
		t.Fatal(err)
	}
	pass()
	if _, err := get(second); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("deleted order still on OrderQ: %v", err)
	}
	if left, _ := local.LoadOrderQ(); len(left) != 0 {
		t.Fatalf("mirror rows left: %v", left)
	}

	// A split after the cutoff on a new order (OrderQ locked or closed the
	// first one): OrderQ refuses a past cutoff, so the new one has none.
	late := &api.Order{ChatID: "g", Restaurant: restaurant, InitiatorID: "1", InitiatorName: "Islam", Status: api.StatusSplit,
		CreatedAt: time.Now().Add(-2 * time.Hour), ClosesAt: time.Now().Add(-90 * time.Minute), Total: 5000,
		Shares: []*api.Share{{Key: "n:amged", Name: "amged", Amount: 5000, Items: []*api.ShareItem{
			{Item: "sauce gebna", Units: big.NewRat(1, 1), Cost: big.NewRat(5000, 1)}}}}}
	lid := save(0, late)
	pass()
	if r, err := get(s.sent[lid].Remote); err != nil || r.Status != "ORDERED" || len(r.Payments) != 1 {
		t.Fatalf("split after the cutoff: %+v %v", r, err)
	}
	if err := s.DeleteOrder(lid); err != nil {
		t.Fatal(err)
	}
	pass()

	// Deleted while the bot was stopped: removed at the next start.
	g := &api.Order{ChatID: "g", Restaurant: restaurant, Status: api.StatusOpen, CreatedAt: time.Now()}
	gid := save(0, g)
	pass()
	gone := s.sent[gid].Remote
	local.DeleteOrder(gid) // behind the mirror's back
	s, _ = New(local, cfg)
	s.LoadOrders()
	pass()
	if _, err := get(gone); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("order deleted while stopped still on OrderQ: %v", err)
	}
}

// TestWorksWithoutOrderQ: with OrderQ unreachable, the bot's store works as
// without the mirror, and doesn't wait for it.
func TestWorksWithoutOrderQ(t *testing.T) {
	local, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	s, err := New(local, Config{URL: "http://127.0.0.1:1/api", Username: "bot", Password: "x"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	started := time.Now()
	data, _ := json.Marshal(&api.Order{ChatID: "g", Restaurant: "Lamada", Status: api.StatusOpen})
	id, err := s.SaveOrder(0, "g", time.Now(), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LearnPrices("Lamada", map[string]*big.Rat{"tortella": big.NewRat(8000, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Learn("lamada", "Lamada", map[string]string{"tortella": "tortella"}, nil); err != nil {
		t.Fatal(err)
	}
	orders, err := s.LoadOrders()
	if err != nil || len(orders) != 1 {
		t.Fatalf("orders %v, err %v", orders, err)
	}
	if err := s.DeleteOrder(id); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 100*time.Millisecond {
		t.Fatalf("store calls took %s: waiting for OrderQ", took)
	}
	if items, _ := s.Items("lamada"); len(items) != 1 {
		t.Fatalf("items %v", items)
	}
}
