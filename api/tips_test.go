package api

import (
	"strings"
	"testing"
)

func (h *harness) privateTo(id string) []string {
	var out []string
	for _, s := range h.msg.sent {
		if s.chat == id {
			out = append(out, s.text)
		}
	}
	return out
}

// Baraka from the real group: "hussein(spicy)" and "5 strips" without an x.
// Each person gets each tip once, privately; a clean list gets none.
func TestTipsArePrivateAndOnce(t *testing.T) {
	h := newHarness(t)
	h.llm.fn = fakeListReader
	h.sayAs("as hakam: Order baraka:\n- 1x 3 strips (hakam)\n- 1x ranch sauce (hussein)", nil)
	if got := h.privateTo("p:hakam"); len(got) != 0 {
		t.Fatalf("tip for a clean list: %q", got)
	}

	h.sayAs("as hussein: Order baraka:\n- 1x 3 strips (hakam)\n- 1x ranch sauce (hussein)\n- 5 strips (hossam, hussein(spicy))", nil)
	got := h.privateTo("p:hussein")
	if len(got) != 1 || !strings.Contains(got[0], `"1x 5 strips spicy (hussein)"`) || !strings.Contains(got[0], "baraka order was still added") {
		t.Fatalf("hussein: %q", got)
	}
	for _, s := range h.msg.sent {
		if s.chat == "g" && strings.Contains(s.text, "tip") {
			t.Fatalf("tip in the group: %q", s.text)
		}
	}

	// The same mistake again: no second tip. A different one: its own tip, once.
	h.sayAs("as hussein: Order baraka:\n- 1x 3 strips (hakam)\n- 2 ranch sauce (hussein, amged(spicy))", nil)
	h.sayAs("as hussein: Order baraka:\n- 1x 3 strips (hakam)\n- 2 ranch sauce (hussein, amged)", nil)
	h.sayAs("as hussein: Order baraka:\n- 1x 3 strips (hakam)\n- 3 ranch sauce (hussein, amged, omar)", nil)
	got = h.privateTo("p:hussein")
	if len(got) != 2 || !strings.Contains(got[1], "quantity first") {
		t.Fatalf("hussein after more lists: %q", got)
	}

	// Remembered across a restart.
	h.restart()
	h.sayAs("as hussein: Order baraka:\n- 1x 3 strips (hakam)\n- 3 ranch sauce (hussein, amged(spicy), omar)", nil)
	if got := h.privateTo("p:hussein"); len(got) != 2 {
		t.Fatalf("after restart: %q", got)
	}
}

func TestListTip(t *testing.T) {
	for raw, want := range map[string]string{
		"- 5 strips (hossam, hussein(spicy), abdelaziz (spicy))": tipOptions,
		"- 4x3 strips (hakam,david,omar,Aley spicy)":             tipOptions,
		"- 2 ranch sauce (hussein,amged)":                        tipQuantity,
		"- 2x ranch sauce (hussein, amged)":                      "",
		"1/3 chicken breast (yasser)":                            "",
		"- 1x Chicken shawerma mozzarella jumbo (mou)":           "",
		"- 1x chicken paneh medium (Nour Bassem)":                "",
	} {
		if got := listTip([]string{raw}); got != want {
			t.Errorf("%q: %q, want %q", raw, got, want)
		}
	}
}
