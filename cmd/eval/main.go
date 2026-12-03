// Command eval runs real Gemini on sample messages (including the real Lamada
// lists) and checks the intent and a few key values. Run it after changing the
// prompt or the model:
//
//	GEMINI_API_KEY=... eval
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"orderbot/api"
	"orderbot/model/gemini"
)

const lamada1 = "Lamada order:\n- 4x crispy zinger tortella(amged, islam)\n- ⁠2x sauce gebna\n- ⁠1x crispy tortella not spicy (yasmina)\n- ⁠1x crispy zinger fino xl (marven)\n- ⁠1x paneh xl fini (marven)\n- ⁠double lambirger (david)"

const lamada3 = "Lamada order:\n- 4x crispy zinger tortella(amged, islam)\n- ⁠1x sauce gebna\n- ⁠1x crispy tortella not spicy (yasmina)\n- ⁠1x crispy zinger fino xl (marven)\n- ⁠1x paneh xl fini (marven)\n- ⁠1x double lambirger (david)\n- ⁠1x shish tawook tortella\n- ⁠2x sweet chilli sauce\n- 1x el akil pane (Omar)"

type sample struct {
	text   string
	status string // status of the Lamada order in the context; "" = no order
	check  func(api.Interpretation) string
}

func intent(want string) func(api.Interpretation) string {
	return func(in api.Interpretation) string {
		if in.Intent != want {
			return fmt.Sprintf("intent %q, want %q", in.Intent, want)
		}
		return ""
	}
}

func main() {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		fmt.Fprintln(os.Stderr, "GEMINI_API_KEY is not set")
		os.Exit(2)
	}
	g := gemini.New(key, os.Getenv("GEMINI_MODEL"), os.Getenv("GEMINI_THINKING"))

	samples := []sample{
		{"@orderbot order from Lamada, close in 30 min", "", func(in api.Interpretation) string {
			if in.Intent != api.IntentOpenOrder || in.Restaurant != "Lamada" || in.CloseInMinutes != 30 {
				return fmt.Sprintf("got %s %q %d", in.Intent, in.Restaurant, in.CloseInMinutes)
			}
			return ""
		}},
		{lamada1, "open", func(in api.Interpretation) string {
			if in.Intent != api.IntentOrderList || len(in.Lines) != 6 {
				return fmt.Sprintf("got %s with %d lines, want 6", in.Intent, len(in.Lines))
			}
			if in.Lines[0].Qty != 4 || len(in.Lines[0].Names) != 2 || in.Lines[5].Qty != 1 || len(in.Lines[1].Names) != 0 {
				return "wrong qty or names"
			}
			return ""
		}},
		{lamada3, "open", func(in api.Interpretation) string {
			if in.Intent != api.IntentOrderList || len(in.Lines) != 9 {
				return fmt.Sprintf("got %s with %d lines, want 9", in.Intent, len(in.Lines))
			}
			return ""
		}},
		{"add 1 pepsi for me please", "open", intent(api.IntentOrderChanges)},
		{"zawedly 2 batates", "open", intent(api.IntentOrderChanges)},
		{"shil el sweet chilli bta3ty", "open", intent(api.IntentOrderChanges)},
		{"who's coming to the office tomorrow?", "open", intent(api.IntentNone)},
		{"khalas ana hatlob dlwa2ty", "open", intent(api.IntentClose)},
		{"1 is 85, 2 is 15, 3 is 80", "closed", func(in api.Interpretation) string {
			if in.Intent != api.IntentSetPrices || len(in.Prices) != 3 || in.Prices[0].UnitPrice != 85 {
				return fmt.Sprintf("got %s %+v", in.Intent, in.Prices)
			}
			return ""
		}},
		{"total 612 delivery 25", "closed", func(in api.Interpretation) string {
			if in.Intent != api.IntentSetTotal || in.Total != 612 || in.Delivery != 25 {
				return fmt.Sprintf("got %s %v %v", in.Intent, in.Total, in.Delivery)
			}
			return ""
		}},
		{"@orderbot I'm marven", "", func(in api.Interpretation) string {
			if in.Intent != api.IntentIdentity || in.Identity == "" {
				return fmt.Sprintf("got %s %q", in.Intent, in.Identity)
			}
			return ""
		}},
	}

	lines := []api.CombinedLine{
		{N: 1, Item: "crispy zinger tortella", Qty: 4, Names: []string{"amged", "islam"}},
		{N: 2, Item: "sauce gebna", Qty: 2},
		{N: 3, Item: "crispy tortella not spicy", Qty: 1, Names: []string{"yasmina"}},
		{N: 4, Item: "sweet chilli sauce", Qty: 2},
	}
	failed := 0
	for _, s := range samples {
		c := api.Context{BotUsername: "orderbot", Message: s.text, KnownRestaurants: []string{"Lamada"}}
		if s.status != "" {
			c.Orders = []api.OrderContext{{Ref: "Lamada", Status: s.status, Lines: lines}}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		in, err := g.Interpret(ctx, c)
		cancel()
		out, _ := json.Marshal(in)
		problem := ""
		if err != nil {
			problem = err.Error()
		} else {
			problem = s.check(in)
		}
		if problem == "" {
			fmt.Printf("PASS  %q\n", firstLine(s.text))
		} else {
			failed++
			fmt.Printf("FAIL  %q: %s\n      %s\n", firstLine(s.text), problem, out)
		}
		time.Sleep(2 * time.Second) // stay inside free-tier rate limits
	}
	fmt.Printf("\n%d/%d passed (model %s)\n", len(samples)-failed, len(samples), g.Model)
	if failed > 0 {
		os.Exit(1)
	}
}

func firstLine(s string) string {
	for i, r := range s {
		if r == '\n' {
			return s[:i] + " ..."
		}
	}
	return s
}
