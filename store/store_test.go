package store

import (
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	id, err := s.SaveOrder(0, "c1", time.Now(), []byte(`{"a":1}`))
	if err != nil || id == 0 {
		t.Fatalf("insert: %v %d", err, id)
	}
	if _, err := s.SaveOrder(id, "c1", time.Now(), []byte(`{"a":2}`)); err != nil {
		t.Fatal(err)
	}
	orders, err := s.LoadOrders()
	if err != nil || string(orders[id]) != `{"a":2}` {
		t.Fatalf("load: %v %v", err, orders)
	}
	if err := s.DeleteOrder(id); err != nil {
		t.Fatal(err)
	}
	if orders, _ := s.LoadOrders(); len(orders) != 0 {
		t.Fatalf("not deleted: %v", orders)
	}

	if err := s.Learn("Lamada", []string{"Crispy Zinger Tortella"}, map[string]string{"zinger tortella": "Crispy Zinger Tortella"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Learn("lamada", []string{"Sauce Gebna"}, nil); err != nil {
		t.Fatal(err)
	}
	rs, _ := s.Restaurants()
	items, _ := s.Items("LAMADA")
	aliases, _ := s.Aliases("Lamada")
	if len(rs) != 1 || len(items) != 2 || aliases["zinger tortella"] != "Crispy Zinger Tortella" {
		t.Fatalf("learn: %v %v %v", rs, items, aliases)
	}

	// Invisible format characters from copy-pastes must not create new keys.
	if err := s.Learn("La\u2060mada", []string{"Fries"}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Items("lamada\u200b"); len(got) != 3 {
		t.Fatalf("format chars split the key: %v", got)
	}
	if rs, _ := s.Restaurants(); len(rs) != 1 {
		t.Fatalf("format chars made a new restaurant: %v", rs)
	}

	if err := s.LinkName("c1", "Marven", "42"); err != nil {
		t.Fatal(err)
	}
	links, _ := s.NameLinks("c1")
	if links["marven"] != "42" {
		t.Fatalf("links: %v", links)
	}
}
