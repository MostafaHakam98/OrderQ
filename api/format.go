package api

import (
	"fmt"
	"strings"
)

func summaryText(o *Order, resolve resolver) string {
	var sb strings.Builder
	people := map[string]bool{}
	for _, l := range o.Lines {
		if len(l.Names) == 0 {
			people["a:"+l.OwnerID] = true
		}
		for _, n := range l.Names {
			if id := resolve(n.Name); id != "" {
				people["a:"+id] = true
			} else {
				people["n:"+norm(n.Name)] = true
			}
		}
	}
	fmt.Fprintf(&sb, "%s order closed (%d people)\n", o.Restaurant, len(people))
	for _, c := range o.combined() {
		fmt.Fprintf(&sb, "%d. %dx %s (%s)\n", c.N, c.Qty, c.Item, strings.Join(c.who, "; "))
	}
	if len(o.Edits) > 0 {
		sb.WriteString("\nChanged by someone else:\n")
		for _, e := range o.Edits {
			fmt.Fprintf(&sb, "- %s\n", e)
		}
	}
	fmt.Fprintf(&sb, "\nAfter ordering, anyone in the order can send a photo of the receipt, or %s can type the prices (\"1 is 85, 2 is 15\") and the total (\"total 612, delivery 25\").",
		o.InitiatorName)
	return sb.String()
}

func splitText(o *Order) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s split: total %s EGP", o.Restaurant, egp(o.Total))
	if o.Delivery > 0 {
		fmt.Fprintf(&sb, " (delivery/tip %s, split equally)", egp(o.Delivery))
	}
	sb.WriteString("\nReact 👍 on this message after you pay.\n\n")
	for _, s := range o.Shares {
		mark := "•"
		if s.Paid {
			mark = "✓"
		}
		fmt.Fprintf(&sb, "%s %s: %s", mark, s.Name, egp(s.Amount))
		if s.Paid {
			sb.WriteString(" (paid)")
		}
		sb.WriteString("\n")
	}
	if len(o.Notes) > 0 {
		sb.WriteString("\nNot as ordered:\n")
		for _, n := range o.Notes {
			fmt.Fprintf(&sb, "- %s\n", n)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// reminderText lists, per person who owes, everything they owe and to whom:
//
//	@ouf:
//	• 50.00 to @aloush (Lamada)
//	• 60.00 to @youssef (Costa)
//
// (one debt per line, so it reads well on a phone)
// so one 👍 confirms all of it. payee names who each order's money goes to
// (its initiator). It returns the unpaid shares it listed.
func reminderText(orders []*Order, payee func(*Order) string) (string, []*Share) {
	var keys []string
	lines := map[string][]string{}
	who := map[string]string{}
	var listed []*Share
	for _, o := range orders {
		for _, s := range o.Shares {
			if s.Paid {
				continue
			}
			if _, ok := lines[s.Key]; !ok {
				keys = append(keys, s.Key)
				who[s.Key] = s.Name
				if s.Username != "" {
					who[s.Key] = "@" + s.Username
				}
			}
			lines[s.Key] = append(lines[s.Key], fmt.Sprintf("%s to %s (%s)", egp(s.Amount), payee(o), o.Restaurant))
			listed = append(listed, s)
		}
	}
	var sb strings.Builder
	sb.WriteString("Payment reminder\n")
	for _, k := range keys {
		fmt.Fprintf(&sb, "\n%s:\n• %s\n", who[k], strings.Join(lines[k], "\n• "))
	}
	sb.WriteString("\nReact 👍 here after you pay: it marks everything under your name as paid.")
	return sb.String(), listed
}
