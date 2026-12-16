// Package orderq mirrors the bot's orders and learned prices to an OrderQ
// server (github.com/MostafaHakam98/OrderQ), used as a backend nobody in the
// groups sees. The bot's own store stays the source of truth: OrderQ gets a
// copy of each change in the background, and the bot never waits for it or
// fails because of it. If OrderQ is down, the bot works as before and the
// copy catches up when it is back.
//
// What OrderQ holds:
//   - restaurants, each with a menu ("Learned from receipts") holding the unit
//     prices of the items the bot learned (never substitutions)
//   - a collection order per bot order, collected by the admin account the
//     bot logs in as, and private (other OrderQ users don't see it). It is
//     OPEN while the bot's order is open or waiting for prices; once split it
//     gets each person's items, the fees and a payment per share, and becomes
//     ORDERED; CLOSED when everyone paid. Payments follow the 👍s, and the
//     other way too: a payment marked paid or unpaid in OrderQ (by a
//     manager, the bot's account, or the payer) is marked in the chat, as a
//     👍 would (see Run).
//   - each person as an OrderQ user. Someone whose WhatsApp number is the
//     phone number on an OrderQ user's profile is that user: their items and
//     payments are on their own account. The numbers are compared here, in
//     the bot; none is sent to OrderQ. Anyone else (an unknown number, a
//     hidden one, Telegram, a name written in a list) gets a user of their
//     own with their display name only, and a username that is a hash of the
//     chat account (or of the group and written name): no phone numbers or
//     chat ids. Its password is random and never kept.
//
// Cancelled orders, and orders the bot deletes (docs/data-retention.md), are
// deleted from OrderQ too.
package orderq

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"orderbot/api"
)

// menuName is the OrderQ menu that holds the prices the bot learned.
const menuName = "Learned from receipts"

// retryAfter is how long the mirror waits before trying OrderQ again.
const retryAfter = time.Minute

// pollEvery is how often payments are read back from OrderQ.
const pollEvery = 20 * time.Second

// Config says which OrderQ to mirror to.
type Config struct {
	URL      string // the API root, e.g. http://orderq:8000/api
	Username string // an OrderQ admin account
	Password string
	// Phones, if set, gives a chat account's phone number, to find its
	// OrderQ user (see Phones).
	Phones Phones
	Log    *slog.Logger
}

// Phones is optional for a chat platform: it knows the phone number of an
// account (digits, with the country code), or "" if it can't tell.
type Phones interface {
	Phone(ctx context.Context, accountID string) (string, error)
}

// Payments takes payments marked in OrderQ to the bot. *api.Service is one.
type Payments interface {
	// SetPaid marks a share and returns whether it is paid now (the bot
	// may keep it as it was).
	SetPaid(ctx context.Context, orderID int64, shareKey string, paid bool, via string) (bool, error)
}

// Local is the bot's own store, which also remembers what was mirrored.
type Local interface {
	api.Store
	SaveOrderQ(orderID int64, data []byte) error
	DeleteOrderQ(orderID int64) error
	LoadOrderQ() (map[int64][]byte, error)
}

// Store is the bot's store, mirroring orders and prices to OrderQ. Run must
// be running for the mirror to happen.
type Store struct {
	Local
	c        *client
	log      *slog.Logger
	phones   Phones
	payments Payments // nil: payments aren't read back

	mu     sync.Mutex
	orders map[int64][]byte               // order id -> latest data to send; nil: delete it
	prices map[string]map[string]*big.Rat // restaurant -> item -> unit price to send
	live   map[int64]bool                 // the orders the bot loaded, once (see LoadOrders)
	wake   chan struct{}

	// Only Run uses these.
	sent        map[int64]*mirror
	restaurants map[string]int64   // lowercase name -> id
	menus       map[int64]int64    // restaurant id -> menu id
	users       map[string]int64   // username -> id
	byPhone     map[string][]int64 // phone digits -> ids of users with that number
	failing     bool
}

// mirror is what was sent to OrderQ for one bot order.
type mirror struct {
	Remote     int64     `json:"remote"` // the OrderQ order id
	Status     string    `json:"status"` // OPEN, ORDERED or CLOSED
	Restaurant string    `json:"restaurant"`
	Cutoff     time.Time `json:"cutoff,omitzero"`
	// Split identifies the split sent (see splitKey); empty before.
	Split string `json:"split,omitempty"`
	// Building: a split was being sent and may be only half there.
	Building bool     `json:"building,omitempty"`
	Payments []int64  `json:"payments,omitempty"` // by share
	Paid     []bool   `json:"paid,omitempty"`
	Keys     []string `json:"keys,omitempty"` // the shares' keys
}

// New wraps local. Nothing is sent before Run.
func New(local Local, c Config) (*Store, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("ORDERQ_URL must be OrderQ's API root, like http://orderq:8000/api, got %q", c.URL)
	}
	if c.Username == "" || c.Password == "" {
		return nil, errors.New("ORDERQ_USERNAME and ORDERQ_PASSWORD are needed with ORDERQ_URL")
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	stored, err := local.LoadOrderQ()
	if err != nil {
		return nil, err
	}
	s := &Store{Local: local, log: c.Log, phones: c.Phones,
		c:      &client{base: strings.TrimRight(c.URL, "/"), username: c.Username, password: c.Password, http: &http.Client{}},
		orders: map[int64][]byte{}, prices: map[string]map[string]*big.Rat{}, wake: make(chan struct{}, 1),
		sent: map[int64]*mirror{}}
	for id, data := range stored {
		m := &mirror{}
		if err := json.Unmarshal(data, m); err != nil {
			s.log.Error("orderq: stored mirror unreadable, skipped", "order_id", id, "err", err)
			continue
		}
		s.sent[id] = m
	}
	return s, nil
}

func (s *Store) SaveOrder(id int64, chatID string, created time.Time, data []byte) (int64, error) {
	id, err := s.Local.SaveOrder(id, chatID, created, data)
	if err == nil {
		s.queue(id, data)
	}
	return id, err
}

func (s *Store) DeleteOrder(id int64) error {
	err := s.Local.DeleteOrder(id)
	if err == nil {
		s.queue(id, nil)
	}
	return err
}

// LoadOrders also sends every order once, catching up on changes made while
// OrderQ was down or the bot stopped, and deletes mirrors of orders that are
// gone.
func (s *Store) LoadOrders() (map[int64][]byte, error) {
	stored, err := s.Local.LoadOrders()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.live = map[int64]bool{}
	for id, data := range stored {
		s.orders[id] = data
		s.live[id] = true
	}
	s.mu.Unlock()
	s.poke()
	return stored, nil
}

// LearnPrices sends the prices to the restaurant's OrderQ menu.
func (s *Store) LearnPrices(restaurant string, prices map[string]*big.Rat) error {
	if pl, ok := s.Local.(api.PriceLearner); ok {
		if err := pl.LearnPrices(restaurant, prices); err != nil {
			return err
		}
	}
	s.mu.Lock()
	m := s.prices[restaurant]
	if m == nil {
		m = map[string]*big.Rat{}
		s.prices[restaurant] = m
	}
	for item, p := range prices {
		m[item] = new(big.Rat).Set(p)
	}
	s.mu.Unlock()
	s.poke()
	return nil
}

func (s *Store) queue(id int64, data []byte) {
	s.mu.Lock()
	s.orders[id] = data
	s.mu.Unlock()
	s.poke()
}

func (s *Store) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ReadPayments makes Run read payments back from OrderQ into p. Call it
// before Run.
func (s *Store) ReadPayments(p Payments) { s.payments = p }

// Run sends changes to OrderQ until ctx ends, retrying what failed every
// retryAfter, and reads payments back every pollEvery.
func (s *Store) Run(ctx context.Context) {
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	for {
		var retry <-chan time.Time
		if !s.pass(ctx) {
			retry = time.After(retryAfter)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		case <-poll.C:
			if err := s.poll(ctx); err != nil {
				s.failed("payments not read back", err)
			}
		}
	}
}

// poll reads back the payments of the splits on OrderQ. One marked there
// (it differs from what was sent) is marked in the chat; if the bot keeps
// it as it was, OrderQ gets the bot's back. Orders with a change waiting to
// be sent are left for the next poll, so the bot's newer change wins.
func (s *Store) poll(ctx context.Context) error {
	if s.payments == nil {
		return nil
	}
	s.mu.Lock()
	queued := map[int64]bool{}
	for id := range s.orders {
		queued[id] = true
	}
	s.mu.Unlock()
	ids := make([]int64, 0, len(s.sent))
	for id, m := range s.sent {
		if m.Split != "" && !m.Building && !queued[id] && len(m.Keys) == len(m.Payments) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		m := s.sent[id]
		var r struct {
			Payments []struct {
				ID     int64 `json:"id"`
				IsPaid bool  `json:"is_paid"`
			} `json:"payments"`
		}
		err := s.c.do(ctx, http.MethodGet, fmt.Sprintf("/orders/%d/", m.Remote), nil, &r)
		if isStatus(err, http.StatusNotFound) {
			continue // deleted in OrderQ: the bot still has it, nothing to read
		}
		if err != nil {
			return err
		}
		remote := map[int64]bool{}
		for _, p := range r.Payments {
			remote[p.ID] = p.IsPaid
		}
		for i, pid := range m.Payments {
			paid, ok := remote[pid]
			if !ok || paid == m.Paid[i] {
				continue
			}
			now, err := s.payments.SetPaid(ctx, id, m.Keys[i], paid, "OrderQ")
			if err != nil {
				s.log.Warn("orderq: payment marked in OrderQ not applied", "order_id", id, "share", m.Keys[i],
					"impact", "OrderQ and the chat disagree until the order changes", "err", err)
				now = paid
			}
			if now != paid {
				body := map[string]any{"is_paid": now, "paid_at": paidAt(now)}
				if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/payments/%d/", pid), body, nil); err != nil {
					return err
				}
			}
			m.Paid[i] = now
			if err := s.save(id, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// pass sends everything queued, oldest order first, and keeps what failed
// queued (unless something newer replaced it). It reports whether all went.
func (s *Store) pass(ctx context.Context) bool {
	s.mu.Lock()
	orders, prices, live := s.orders, s.prices, s.live
	s.orders, s.prices, s.live = map[int64][]byte{}, map[string]map[string]*big.Rat{}, nil
	s.mu.Unlock()
	if live != nil {
		for id := range s.sent {
			if _, queued := orders[id]; !queued && !live[id] {
				orders[id] = nil // deleted while the bot was stopped
			}
		}
	}

	ok := true
	ids := make([]int64, 0, len(orders))
	for id := range orders {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if ctx.Err() != nil {
			return true
		}
		if err := s.syncOrder(ctx, id, orders[id]); err != nil {
			ok = false
			s.failed("order not mirrored", err, "order_id", id)
			s.mu.Lock()
			if _, newer := s.orders[id]; !newer {
				s.orders[id] = orders[id]
			}
			s.mu.Unlock()
		}
	}
	for restaurant, items := range prices {
		if ctx.Err() != nil {
			return true
		}
		if err := s.syncPrices(ctx, restaurant, items); err != nil {
			ok = false
			s.failed("prices not mirrored", err, "restaurant", restaurant)
			s.mu.Lock()
			m := s.prices[restaurant]
			if m == nil {
				m = map[string]*big.Rat{}
				s.prices[restaurant] = m
			}
			for item, p := range items {
				if _, newer := m[item]; !newer {
					m[item] = p
				}
			}
			s.mu.Unlock()
		}
	}
	if ok && s.failing {
		s.failing = false
		s.log.Info("orderq: mirror caught up")
	}
	return ok
}

// failed logs a failure: a warning when OrderQ starts failing, then quietly
// until it works again, since it is retried every minute.
func (s *Store) failed(msg string, err error, args ...any) {
	args = append(args, "impact", "OrderQ shows an older copy, retrying every minute", "err", err)
	if s.failing {
		s.log.Debug("orderq: "+msg, args...)
		return
	}
	s.failing = true
	s.log.Warn("orderq: "+msg, args...)
}

// syncOrder makes OrderQ's copy of order id match data (nil: deleted).
func (s *Store) syncOrder(ctx context.Context, id int64, data []byte) error {
	var o api.Order
	if data != nil {
		if err := json.Unmarshal(data, &o); err != nil {
			return fmt.Errorf("unreadable order: %w", err)
		}
	}
	if data == nil || o.Status == api.StatusCancelled || o.Status == api.StatusDone {
		return s.drop(ctx, id)
	}
	split := ""
	var users []int64
	if o.Status == api.StatusSplit {
		var err error
		if users, err = s.shareUsers(ctx, &o); err != nil {
			return err
		}
		split = splitKey(&o, users)
	}
	m := s.sent[id]
	if m != nil && (m.Building || (m.Split != split && m.Status != "OPEN")) {
		// The split changed (a fixed receipt, a written name claimed by its
		// account, someone's number now on an OrderQ profile) after OrderQ
		// locked the order, or was left half sent: start it again.
		if err := s.drop(ctx, id); err != nil {
			return err
		}
		m = nil
	}
	if m != nil && split != "" && m.Split != split {
		// Items only go on an open order, and OrderQ's own jobs may have
		// moved it on: they lock orders at their cutoff and close stale ones.
		status, err := s.status(ctx, m.Remote)
		if err != nil {
			return err
		}
		if status != "OPEN" {
			if err := s.drop(ctx, id); err != nil {
				return err
			}
			m = nil
		}
	}
	restaurant := restaurantName(o.Restaurant)
	rid, err := s.restaurant(ctx, restaurant)
	if err != nil {
		return err
	}
	if m == nil {
		body := map[string]any{"restaurant": rid, "delivery_fee": "0", "tip": "0", "service_fee": "0",
			"fee_split_rule": "custom", "is_private": true}
		if c := cutoffTime(o.ClosesAt); c != nil {
			body["cutoff_time"] = c
		}
		var out struct {
			ID int64 `json:"id"`
		}
		if err := s.c.do(ctx, http.MethodPost, "/orders/", body, &out); err != nil {
			return err
		}
		m = &mirror{Remote: out.ID, Status: "OPEN", Restaurant: restaurant, Cutoff: o.ClosesAt}
		if err := s.save(id, m); err != nil {
			return err
		}
		s.log.Debug("orderq: order mirrored", "order_id", id, "remote", m.Remote)
	}
	if m.Restaurant != restaurant || !m.Cutoff.Equal(o.ClosesAt) {
		body := map[string]any{"restaurant": rid, "cutoff_time": cutoffTime(o.ClosesAt)}
		if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/orders/%d/", m.Remote), body, nil); err != nil {
			return err
		}
		m.Restaurant, m.Cutoff = restaurant, o.ClosesAt
		if err := s.save(id, m); err != nil {
			return err
		}
	}
	if split != "" && m.Split != split {
		if err := s.sendSplit(ctx, id, &o, m, split, users); err != nil {
			return err
		}
	}
	return s.sendPayments(ctx, id, &o, m)
}

// sendSplit gives OrderQ's open order the split: items, fees, payments.
func (s *Store) sendSplit(ctx context.Context, id int64, o *api.Order, m *mirror, split string, users []int64) error {
	m.Building = true
	if err := s.save(id, m); err != nil {
		return err
	}
	order := fmt.Sprintf("/orders/%d/", m.Remote)
	var items int64
	var rows [][]row
	for _, sh := range o.Shares {
		rs := rowsOf(sh)
		for _, r := range rs {
			items += r.qty * r.price
		}
		rows = append(rows, rs)
	}
	delivery := int64(0)
	for _, sh := range o.Shares {
		if len(sh.Items) > 0 {
			delivery = o.Delivery // otherwise each row is a whole share, fees in
			break
		}
	}
	fees := map[string]any{"delivery_fee": decimal(delivery), "tip": "0",
		"service_fee": decimal(o.Total - items - delivery), "fee_split_rule": "custom"}
	if err := s.c.do(ctx, http.MethodPatch, order, fees, nil); err != nil {
		return err
	}
	for i, rs := range rows {
		for _, r := range rs {
			body := map[string]any{"order": m.Remote, "user": users[i], "custom_name": r.name,
				"custom_price": decimal(r.price), "quantity": r.qty}
			if err := s.c.do(ctx, http.MethodPost, "/order-items/", body, nil); err != nil {
				return err
			}
		}
	}
	// Locking with the custom fee split makes a payment per user of the
	// amounts given (OrderQ before its custom_amounts makes none: then
	// they are added below). Shares never share a user (see shareUsers).
	amounts := map[string]string{}
	for i, sh := range o.Shares {
		amounts[fmt.Sprint(users[i])] = decimal(sh.Amount)
	}
	var locked struct {
		Payments []struct {
			ID   int64 `json:"id"`
			User int64 `json:"user"`
		} `json:"payments"`
	}
	if err := s.c.do(ctx, http.MethodPost, order+"lock/", map[string]any{"custom_amounts": amounts}, nil); err != nil {
		return err
	}
	// Read again: lock's own reply can list the payments as before it.
	if err := s.c.do(ctx, http.MethodGet, order, nil, &locked); err != nil {
		return err
	}
	made := map[int64]int64{} // user -> payment
	for _, p := range locked.Payments {
		made[p.User] = p.ID
	}
	m.Payments, m.Paid, m.Keys = make([]int64, len(o.Shares)), make([]bool, len(o.Shares)), make([]string, len(o.Shares))
	for i, sh := range o.Shares {
		m.Keys[i] = sh.Key
		if pid, ok := made[users[i]]; ok {
			m.Payments[i] = pid // unpaid: sendPayments marks the paid ones
			continue
		}
		body := map[string]any{"order": m.Remote, "user": users[i], "amount": decimal(sh.Amount), "is_paid": sh.Paid, "paid_at": paidAt(sh.Paid)}
		var out struct {
			ID int64 `json:"id"`
		}
		if err := s.c.do(ctx, http.MethodPost, "/payments/", body, &out); err != nil {
			return err
		}
		m.Payments[i], m.Paid[i] = out.ID, sh.Paid
	}
	if err := s.c.do(ctx, http.MethodPost, order+"mark_ordered/", nil, nil); err != nil {
		return err
	}
	m.Status, m.Split, m.Building = "ORDERED", split, false
	if err := s.save(id, m); err != nil {
		return err
	}
	s.log.Debug("orderq: split mirrored", "order_id", id, "remote", m.Remote, "shares", len(o.Shares))
	return nil
}

// sendPayments marks OrderQ's payments as the shares are, and closes the
// order when everyone paid.
func (s *Store) sendPayments(ctx context.Context, id int64, o *api.Order, m *mirror) error {
	if m.Split == "" {
		return nil
	}
	if len(m.Keys) != len(m.Payments) && len(o.Shares) == len(m.Payments) {
		// Sent before the keys were kept (for reading payments back). The
		// split is the same, so its shares are.
		for _, sh := range o.Shares {
			m.Keys = append(m.Keys, sh.Key)
		}
		if err := s.save(id, m); err != nil {
			return err
		}
	}
	all := true
	for i, sh := range o.Shares {
		all = all && sh.Paid
		if i >= len(m.Payments) || sh.Paid == m.Paid[i] {
			continue
		}
		body := map[string]any{"is_paid": sh.Paid, "paid_at": paidAt(sh.Paid)}
		if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/payments/%d/", m.Payments[i]), body, nil); err != nil {
			return err
		}
		m.Paid[i] = sh.Paid
		if err := s.save(id, m); err != nil {
			return err
		}
	}
	if all && m.Status == "ORDERED" {
		if err := s.c.do(ctx, http.MethodPost, fmt.Sprintf("/orders/%d/close/", m.Remote), nil, nil); err != nil {
			// OrderQ may have closed it itself (stale orders are auto-closed).
			if status, serr := s.status(ctx, m.Remote); !isStatus(err, http.StatusBadRequest) || serr != nil || status != "CLOSED" {
				return err
			}
		}
		m.Status = "CLOSED"
		return s.save(id, m)
	}
	return nil
}

// status is the OrderQ order's status; "" if it was deleted there.
func (s *Store) status(ctx context.Context, remote int64) (string, error) {
	var r struct {
		Status string `json:"status"`
	}
	err := s.c.do(ctx, http.MethodGet, fmt.Sprintf("/orders/%d/", remote), nil, &r)
	if isStatus(err, http.StatusNotFound) {
		return "", nil
	}
	return r.Status, err
}

// drop deletes OrderQ's copy of order id, if it has one.
func (s *Store) drop(ctx context.Context, id int64) error {
	m := s.sent[id]
	if m == nil {
		return nil
	}
	err := s.c.do(ctx, http.MethodDelete, fmt.Sprintf("/orders/%d/", m.Remote), nil, nil)
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return err
	}
	if err := s.Local.DeleteOrderQ(id); err != nil {
		return err
	}
	delete(s.sent, id)
	s.log.Debug("orderq: mirrored order deleted", "order_id", id, "remote", m.Remote)
	return nil
}

func (s *Store) save(id int64, m *mirror) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := s.Local.SaveOrderQ(id, data); err != nil {
		return err
	}
	s.sent[id] = m
	return nil
}

// syncPrices puts the prices on the restaurant's menu of learned prices.
func (s *Store) syncPrices(ctx context.Context, restaurant string, prices map[string]*big.Rat) error {
	rid, err := s.restaurant(ctx, restaurantName(restaurant))
	if err != nil {
		return err
	}
	mid, err := s.menu(ctx, rid)
	if err != nil {
		return err
	}
	var have []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Price string `json:"price"`
	}
	if err := s.c.list(ctx, "/menu-items/", url.Values{"menu": {fmt.Sprint(mid)}}, &have); err != nil {
		return err
	}
	byName := map[string]int{}
	for i, it := range have {
		byName[strings.ToLower(it.Name)] = i
	}
	for item, p := range prices {
		price := round(p)
		if price <= 0 {
			continue
		}
		if i, ok := byName[strings.ToLower(item)]; ok {
			if have[i].Price == decimal(price) {
				continue
			}
			if err := s.c.do(ctx, http.MethodPatch, fmt.Sprintf("/menu-items/%d/", have[i].ID), map[string]any{"price": decimal(price)}, nil); err != nil {
				return err
			}
			continue
		}
		body := map[string]any{"menu": mid, "name": item, "price": decimal(price), "is_available": true}
		if err := s.c.do(ctx, http.MethodPost, "/menu-items/", body, nil); err != nil {
			return err
		}
	}
	s.log.Debug("orderq: prices mirrored", "restaurant", restaurant, "items", len(prices))
	return nil
}

// restaurant is the id of OrderQ's restaurant called name, added if missing.
func (s *Store) restaurant(ctx context.Context, name string) (int64, error) {
	if s.restaurants == nil {
		var all []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		if err := s.c.list(ctx, "/restaurants/", nil, &all); err != nil {
			return 0, err
		}
		s.restaurants = map[string]int64{}
		for _, r := range all {
			s.restaurants[strings.ToLower(r.Name)] = r.ID
		}
	}
	if id, ok := s.restaurants[strings.ToLower(name)]; ok {
		return id, nil
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := s.c.do(ctx, http.MethodPost, "/restaurants/", map[string]any{"name": name}, &out); err != nil {
		return 0, err
	}
	s.restaurants[strings.ToLower(name)] = out.ID
	return out.ID, nil
}

// menu is the id of the restaurant's menu of learned prices, added if missing.
func (s *Store) menu(ctx context.Context, restaurant int64) (int64, error) {
	if id, ok := s.menus[restaurant]; ok {
		return id, nil
	}
	var all []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := s.c.list(ctx, "/menus/", url.Values{"restaurant": {fmt.Sprint(restaurant)}}, &all); err != nil {
		return 0, err
	}
	id := int64(0)
	for _, m := range all {
		if m.Name == menuName {
			id = m.ID
		}
	}
	if id == 0 {
		var out struct {
			ID int64 `json:"id"`
		}
		if err := s.c.do(ctx, http.MethodPost, "/menus/", map[string]any{"restaurant": restaurant, "name": menuName, "is_active": true}, &out); err != nil {
			return 0, err
		}
		id = out.ID
	}
	if s.menus == nil {
		s.menus = map[int64]int64{}
	}
	s.menus[restaurant] = id
	return id, nil
}

// loadUsers reads OrderQ's users: by username, and by phone number.
func (s *Store) loadUsers(ctx context.Context) error {
	var all []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Phone    string `json:"phone"`
	}
	if err := s.c.list(ctx, "/users/", nil, &all); err != nil {
		return err
	}
	s.users, s.byPhone = map[string]int64{}, map[string][]int64{}
	for _, u := range all {
		s.users[u.Username] = u.ID
		if p := digits(u.Phone); len(p) >= minPhone {
			s.byPhone[p] = append(s.byPhone[p], u.ID)
		}
	}
	return nil
}

// shareUsers is the OrderQ user of each of o's shares. Users are read again
// each time, so numbers added to profiles since are found.
func (s *Store) shareUsers(ctx context.Context, o *api.Order) ([]int64, error) {
	if err := s.loadUsers(ctx); err != nil {
		return nil, err
	}
	out := make([]int64, len(o.Shares))
	used := map[int64]bool{}
	for i, sh := range o.Shares {
		// Payments are per user, so two shares can't be one user's: a
		// number matching a user another share already has is ignored.
		if id := s.byAccount(ctx, sh.AccountID); id != 0 && !used[id] {
			out[i], used[id] = id, true
			continue
		}
		id, err := s.user(ctx, username(o.ChatID, sh), sh.Name)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

// byAccount is the OrderQ user whose profile has the account's phone number,
// or 0: no number, no such user, or several (then nobody is guessed).
func (s *Store) byAccount(ctx context.Context, accountID string) int64 {
	if s.phones == nil || accountID == "" {
		return 0
	}
	phone, err := s.phones.Phone(ctx, accountID)
	if err != nil {
		s.log.Debug("orderq: phone number unknown", "account", accountID, "err", err)
		return 0
	}
	var ids []int64
	for p, users := range s.byPhone {
		if samePhone(phone, p) {
			ids = append(ids, users...)
		}
	}
	if len(ids) > 1 {
		s.log.Warn("orderq: several OrderQ users have this account's number", "account", accountID, "users", ids,
			"impact", "their items and payments go to an anonymous user", "fix", "keep the number on one profile")
		return 0
	}
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// minPhone is the fewest digits a number is matched on.
const minPhone = 8

// samePhone says whether chat (as WhatsApp gives it: country code, no plus)
// and profile (as someone typed it into OrderQ) are the same number. A
// profile number written the national way ("0100 123 4567") matches the
// international one ("201001234567") it ends.
func samePhone(chat, profile string) bool {
	chat, profile = digits(chat), digits(profile)
	if len(chat) < minPhone || len(profile) < minPhone {
		return false
	}
	profile = strings.TrimPrefix(profile, "00") // 00 20 100...: international
	if chat == profile {
		return true
	}
	national := strings.TrimPrefix(profile, "0")
	return national != profile && len(national) >= minPhone && strings.HasSuffix(chat, national)
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// user is the id of OrderQ's user called username, added if missing.
func (s *Store) user(ctx context.Context, username, name string) (int64, error) {
	if s.users == nil {
		if err := s.loadUsers(ctx); err != nil {
			return 0, err
		}
	}
	if id, ok := s.users[username]; ok {
		return id, nil
	}
	pw := make([]byte, 24)
	rand.Read(pw)
	password := base64.RawURLEncoding.EncodeToString(pw)
	if r := []rune(name); len(r) > 150 {
		name = string(r[:150])
	}
	body := map[string]any{"username": username, "password": password, "password_confirm": password, "first_name": name, "role": "user"}
	var out struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if err := s.c.do(ctx, http.MethodPost, "/auth/register/", body, &out); err != nil {
		// Made by someone else meanwhile?
		if isStatus(err, http.StatusBadRequest) && s.loadUsers(ctx) == nil {
			if id, ok := s.users[username]; ok {
				return id, nil
			}
		}
		return 0, err
	}
	s.users[username] = out.User.ID
	return out.User.ID, nil
}

// username is a share's person on OrderQ: their chat account, or the name
// written in this group's orders, hashed.
func username(chatID string, sh *api.Share) string {
	key := "account|" + sh.AccountID
	if sh.AccountID == "" {
		key = "name|" + chatID + "|" + sh.Key
	}
	sum := sha256.Sum256([]byte(key))
	return "chat-" + hex.EncodeToString(sum[:10])
}

func restaurantName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "Unnamed restaurant"
	}
	return strings.TrimSpace(name)
}

// splitKey identifies a split: who pays what for which items, and the
// OrderQ users the shares go to. Payments are left out: they are updated in
// place.
func splitKey(o *api.Order, users []int64) string {
	type share struct {
		Key    string
		User   int64
		Amount int64
		Items  []*api.ShareItem
	}
	v := struct {
		Total, Delivery int64
		Shares          []share
	}{Total: o.Total, Delivery: o.Delivery}
	for i, sh := range o.Shares {
		v.Shares = append(v.Shares, share{sh.Key, users[i], sh.Amount, sh.Items})
	}
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// row is one OrderQ order item: qty at price piasters.
type row struct {
	name       string
	qty, price int64
}

// rowsOf is a share's items as OrderQ order items. OrderQ counts whole units
// at a price in piasters, so a part of a line ("pizza" split between two)
// or units whose price isn't whole piasters are one item at their cost,
// named with what they are: "Pizza (1/2)", "Latte (×3)".
func rowsOf(sh *api.Share) []row {
	if len(sh.Items) == 0 {
		return []row{{name: "Share", qty: 1, price: sh.Amount}}
	}
	var out []row
	for _, it := range sh.Items {
		cost := round(it.Cost)
		if cost <= 0 || it.Units == nil || it.Units.Sign() <= 0 {
			continue
		}
		if it.Units.IsInt() {
			if n := it.Units.Num().Int64(); cost%n == 0 {
				out = append(out, row{name: it.Item, qty: n, price: cost / n})
				continue
			}
			out = append(out, row{name: fmt.Sprintf("%s (×%s)", it.Item, it.Units.Num()), qty: 1, price: cost})
			continue
		}
		out = append(out, row{name: fmt.Sprintf("%s (%s)", it.Item, it.Units.RatString()), qty: 1, price: cost})
	}
	return out
}

// round is r piasters to the nearest whole piaster.
func round(r *big.Rat) int64 {
	n := new(big.Int).Mul(r.Num(), big.NewInt(2))
	n.Add(n, r.Denom())
	n.Div(n, new(big.Int).Mul(r.Denom(), big.NewInt(2)))
	return n.Int64()
}

// decimal formats piasters as OrderQ's EGP decimals: "83.37".
func decimal(p int64) string {
	sign := ""
	if p < 0 {
		sign, p = "-", -p
	}
	return fmt.Sprintf("%s%d.%02d", sign, p/100, p%100)
}

// cutoffTime is an order's cutoff as OrderQ takes it: none once it has
// passed, since OrderQ refuses a cutoff in the past (as when a split goes on
// a new order after OrderQ locked or closed the first at its cutoff).
func cutoffTime(t time.Time) any {
	if t.IsZero() || !t.After(time.Now()) {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func paidAt(paid bool) any {
	if !paid {
		return nil
	}
	return time.Now().UTC().Format(time.RFC3339)
}
