// Package store keeps the bot's data in one SQLite file.
//
// Orders and Instapay requests are stored as JSON blobs and deleted by the
// bot (see docs/data-retention.md). Restaurants, items, aliases, name links,
// payment links, the tips it sent, and when it last reminded are kept. What was mirrored to OrderQ
// goes with its order. Keys are made by the caller: the store keeps
// and matches them as given.
package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type Store struct{ db *sql.DB }

// Open opens (or creates) the database at path. Use ":memory:" for tests.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer; also keeps ":memory:" a single database
	for _, q := range []string{"PRAGMA busy_timeout = 5000", "PRAGMA journal_mode = WAL", schema} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("init db: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// SaveOrder inserts (id == 0) or updates an order and returns its id.
func (s *Store) SaveOrder(id int64, chatID string, created time.Time, data []byte) (int64, error) {
	if id == 0 {
		return s.insert(`INSERT INTO orders(chat_id, created_at, data) VALUES(?, ?, ?)`, chatID, created.Unix(), string(data))
	}
	_, err := s.db.Exec(`UPDATE orders SET data = ? WHERE id = ?`, string(data), id)
	return id, err
}

func (s *Store) DeleteOrder(id int64) error {
	_, err := s.db.Exec(`DELETE FROM orders WHERE id = ?`, id)
	return err
}

// LoadOrders returns every stored order by id.
func (s *Store) LoadOrders() (map[int64][]byte, error) { return s.blobs(`SELECT id, data FROM orders`) }

// SaveRequest inserts (id == 0) or updates an Instapay request and returns its id.
func (s *Store) SaveRequest(id int64, chatID string, data []byte) (int64, error) {
	if id == 0 {
		return s.insert(`INSERT INTO requests(chat_id, data) VALUES(?, ?)`, chatID, string(data))
	}
	_, err := s.db.Exec(`UPDATE requests SET data = ? WHERE id = ?`, string(data), id)
	return id, err
}

func (s *Store) DeleteRequest(id int64) error {
	_, err := s.db.Exec(`DELETE FROM requests WHERE id = ?`, id)
	return err
}

// LoadRequests returns every stored Instapay request by id.
func (s *Store) LoadRequests() (map[int64][]byte, error) {
	return s.blobs(`SELECT id, data FROM requests`)
}

// Restaurants returns all known restaurant names.
func (s *Store) Restaurants() ([]string, error) {
	return s.strings(`SELECT name FROM restaurants ORDER BY name`)
}

// Items returns the item names learned for a restaurant.
func (s *Store) Items(restaurantKey string) ([]string, error) {
	return s.strings(`SELECT name FROM items WHERE restaurant = ? ORDER BY name`, restaurantKey)
}

// Aliases returns phrase -> item name for a restaurant.
func (s *Store) Aliases(restaurantKey string) (map[string]string, error) {
	return s.pairs(`SELECT phrase, item FROM aliases WHERE restaurant = ?`, restaurantKey)
}

// Learn saves a restaurant's name, its items (key -> name) and aliases
// (phrase -> item name), replacing what was stored under the same keys.
func (s *Store) Learn(restaurantKey, restaurant string, items, aliases map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO restaurants(key, name) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET name = excluded.name`, restaurantKey, restaurant); err != nil {
		return err
	}
	for k, name := range items {
		if _, err := tx.Exec(`INSERT INTO items(restaurant, key, name) VALUES(?, ?, ?) ON CONFLICT DO UPDATE SET name = excluded.name`, restaurantKey, k, name); err != nil {
			return err
		}
	}
	for phrase, it := range aliases {
		if _, err := tx.Exec(`INSERT INTO aliases(restaurant, phrase, item) VALUES(?, ?, ?) ON CONFLICT DO UPDATE SET item = excluded.item`, restaurantKey, phrase, it); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LinkName stores that a written name in a chat belongs to an account.
func (s *Store) LinkName(chatID, nameKey, accountID string) error {
	_, err := s.db.Exec(`INSERT INTO name_links(chat_id, name, account_id) VALUES(?, ?, ?)
		ON CONFLICT DO UPDATE SET account_id = excluded.account_id`, chatID, nameKey, accountID)
	return err
}

// NameLinks returns name -> account id for a chat.
func (s *Store) NameLinks(chatID string) (map[string]string, error) {
	return s.pairs(`SELECT name, account_id FROM name_links WHERE chat_id = ?`, chatID)
}

// SavePayLink stores an account's payment link in a chat, replacing any
// earlier one.
func (s *Store) SavePayLink(chatID, accountID, link string) error {
	_, err := s.db.Exec(`INSERT INTO pay_links(chat_id, account_id, link, updated_at) VALUES(?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET link = excluded.link, updated_at = excluded.updated_at`,
		chatID, accountID, link, time.Now().Unix())
	return err
}

func (s *Store) DeletePayLink(chatID, accountID string) error {
	_, err := s.db.Exec(`DELETE FROM pay_links WHERE chat_id = ? AND account_id = ?`, chatID, accountID)
	return err
}

// PayLinks returns account id -> payment link for a chat.
func (s *Store) PayLinks(chatID string) (map[string]string, error) {
	return s.pairs(`SELECT account_id, link FROM pay_links WHERE chat_id = ?`, chatID)
}

// TipsSent lists the tips already sent to an account.
func (s *Store) TipsSent(accountID string) ([]string, error) {
	return s.strings(`SELECT tip FROM tips WHERE account_id = ?`, accountID)
}

// MarkTip records that a tip was sent to an account.
func (s *Store) MarkTip(accountID, tip string) error {
	_, err := s.db.Exec(`INSERT INTO tips(account_id, tip, at) VALUES(?, ?, ?) ON CONFLICT DO NOTHING`,
		accountID, tip, time.Now().Unix())
	return err
}

// LastReminder is when the scheduled payment reminders were last sent, or
// the zero time if never.
func (s *Store) LastReminder() (time.Time, error) {
	var at int64
	err := s.db.QueryRow(`SELECT at FROM last_reminder WHERE id = 1`).Scan(&at)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(at, 0), nil
}

// SetLastReminder records when the scheduled payment reminders were sent.
func (s *Store) SetLastReminder(t time.Time) error {
	_, err := s.db.Exec(`INSERT INTO last_reminder(id, at) VALUES(1, ?)
		ON CONFLICT(id) DO UPDATE SET at = excluded.at`, t.Unix())
	return err
}

// SaveOrderQ keeps what package orderq last sent to OrderQ for an order.
func (s *Store) SaveOrderQ(orderID int64, data []byte) error {
	_, err := s.db.Exec(`INSERT INTO orderq_orders(order_id, data) VALUES(?, ?)
		ON CONFLICT(order_id) DO UPDATE SET data = excluded.data`, orderID, string(data))
	return err
}

func (s *Store) DeleteOrderQ(orderID int64) error {
	_, err := s.db.Exec(`DELETE FROM orderq_orders WHERE order_id = ?`, orderID)
	return err
}

// LoadOrderQ returns what was sent to OrderQ, by order id.
func (s *Store) LoadOrderQ() (map[int64][]byte, error) {
	return s.blobs(`SELECT order_id, data FROM orderq_orders`)
}

func (s *Store) insert(q string, args ...any) (int64, error) {
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) blobs(q string) (map[int64][]byte, error) {
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]byte{}
	for rows.Next() {
		var id int64
		var data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[id] = []byte(data)
	}
	return out, rows.Err()
}

func (s *Store) strings(q string, args ...any) ([]string, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) pairs(q string, args ...any) (map[string]string, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
