// Package store keeps the bot's data in one SQLite file.
//
// Orders are stored as JSON blobs and deleted by the bot after a week (unless
// someone still owes). Restaurants, items, aliases and name links are permanent.
package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// Store is a SQLite-backed store.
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

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// key matches api's norm: lower case, no invisible format characters
// (U+2060, U+200B-U+200F, U+FEFF, ...), single spaces.
func key(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// SaveOrder inserts (id == 0) or updates an order and returns its id.
func (s *Store) SaveOrder(id int64, chatID string, created time.Time, data []byte) (int64, error) {
	if id == 0 {
		res, err := s.db.Exec(`INSERT INTO orders(chat_id, created_at, data) VALUES(?, ?, ?)`,
			chatID, created.Unix(), string(data))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.Exec(`UPDATE orders SET data = ? WHERE id = ?`, string(data), id)
	return id, err
}

// DeleteOrder deletes an order.
func (s *Store) DeleteOrder(id int64) error {
	_, err := s.db.Exec(`DELETE FROM orders WHERE id = ?`, id)
	return err
}

// LoadOrders returns every stored order by id.
func (s *Store) LoadOrders() (map[int64][]byte, error) {
	rows, err := s.db.Query(`SELECT id, data FROM orders`)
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

// SaveRequest inserts (id == 0) or updates an Instapay request and returns its id.
func (s *Store) SaveRequest(id int64, chatID string, data []byte) (int64, error) {
	if id == 0 {
		res, err := s.db.Exec(`INSERT INTO requests(chat_id, data) VALUES(?, ?)`, chatID, string(data))
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.Exec(`UPDATE requests SET data = ? WHERE id = ?`, string(data), id)
	return id, err
}

// DeleteRequest deletes an Instapay request.
func (s *Store) DeleteRequest(id int64) error {
	_, err := s.db.Exec(`DELETE FROM requests WHERE id = ?`, id)
	return err
}

// LoadRequests returns every stored Instapay request by id.
func (s *Store) LoadRequests() (map[int64][]byte, error) {
	rows, err := s.db.Query(`SELECT id, data FROM requests`)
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

// Restaurants returns all known restaurant names.
func (s *Store) Restaurants() ([]string, error) {
	return s.strings(`SELECT name FROM restaurants ORDER BY name`)
}

// Items returns the known item names of a restaurant.
func (s *Store) Items(restaurant string) ([]string, error) {
	return s.strings(`SELECT name FROM items WHERE restaurant = ? ORDER BY name`, key(restaurant))
}

// Aliases returns phrase -> item name for a restaurant.
func (s *Store) Aliases(restaurant string) (map[string]string, error) {
	return s.pairs(`SELECT phrase, item FROM aliases WHERE restaurant = ?`, key(restaurant))
}

// Learn saves a restaurant, its item names and aliases.
func (s *Store) Learn(restaurant string, items []string, aliases map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r := key(restaurant)
	if _, err := tx.Exec(`INSERT INTO restaurants(key, name) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET name = excluded.name`, r, restaurant); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := tx.Exec(`INSERT INTO items(restaurant, key, name) VALUES(?, ?, ?) ON CONFLICT DO UPDATE SET name = excluded.name`, r, key(it), it); err != nil {
			return err
		}
	}
	for phrase, it := range aliases {
		if _, err := tx.Exec(`INSERT INTO aliases(restaurant, phrase, item) VALUES(?, ?, ?) ON CONFLICT DO UPDATE SET item = excluded.item`, r, key(phrase), it); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LinkName stores that a written name in a chat belongs to an account.
func (s *Store) LinkName(chatID, name, accountID string) error {
	_, err := s.db.Exec(`INSERT INTO name_links(chat_id, name, account_id) VALUES(?, ?, ?)
		ON CONFLICT DO UPDATE SET account_id = excluded.account_id`, chatID, key(name), accountID)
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

// DeletePayLink removes an account's payment link in a chat.
func (s *Store) DeletePayLink(chatID, accountID string) error {
	_, err := s.db.Exec(`DELETE FROM pay_links WHERE chat_id = ? AND account_id = ?`, chatID, accountID)
	return err
}

// PayLinks returns account id -> payment link for a chat.
func (s *Store) PayLinks(chatID string) (map[string]string, error) {
	return s.pairs(`SELECT account_id, link FROM pay_links WHERE chat_id = ?`, chatID)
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
