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

	// Learning again under the same keys adds to, and renames, what is known.
	if err := s.Learn("lamada", "Lamada", map[string]string{"crispy zinger tortella": "Crispy Zinger Tortella"},
		map[string]string{"zinger tortella": "Crispy Zinger Tortella"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Learn("lamada", "LAMADA", map[string]string{"sauce gebna": "Sauce Gebna", "crispy zinger tortella": "Crispy zinger tortella"}, nil); err != nil {
		t.Fatal(err)
	}
	rs, _ := s.Restaurants()
	items, _ := s.Items("lamada")
	aliases, _ := s.Aliases("lamada")
	if len(rs) != 1 || rs[0] != "LAMADA" || len(items) != 2 || items[0] != "Crispy zinger tortella" ||
		aliases["zinger tortella"] != "Crispy Zinger Tortella" {
		t.Fatalf("learn: %v %v %v", rs, items, aliases)
	}

	if err := s.LinkName("c1", "marven", "42"); err != nil {
		t.Fatal(err)
	}
	links, _ := s.NameLinks("c1")
	if links["marven"] != "42" {
		t.Fatalf("links: %v", links)
	}

	if err := s.SavePayLink("c1", "42", "https://ipn.eg/S/a/instapay/1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePayLink("c1", "42", "https://ipn.eg/S/a/instapay/2"); err != nil {
		t.Fatal(err)
	}
	if pl, _ := s.PayLinks("c1"); pl["42"] != "https://ipn.eg/S/a/instapay/2" {
		t.Fatalf("pay links: %v", pl)
	}
	if err := s.DeletePayLink("c1", "42"); err != nil {
		t.Fatal(err)
	}
	if pl, _ := s.PayLinks("c1"); len(pl) != 0 {
		t.Fatalf("pay link not deleted: %v", pl)
	}
}
