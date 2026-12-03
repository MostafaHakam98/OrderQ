package api

import (
	"fmt"
	"strings"
	"time"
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

func reminderText(orders []*Order, loc *time.Location) string {
	var sb strings.Builder
	sb.WriteString("Payment reminder\n")
	for _, o := range orders {
		var unpaid []string
		for _, s := range o.Shares {
			if s.Paid {
				continue
			}
			who := s.Name
			if s.Username != "" {
				who = "@" + s.Username
			}
			unpaid = append(unpaid, fmt.Sprintf("%s %s", who, egp(s.Amount)))
		}
		fmt.Fprintf(&sb, "%s (%s): %s\n", o.Restaurant, o.CreatedAt.In(loc).Format("2 Jan"), strings.Join(unpaid, ", "))
	}
	sb.WriteString("React 👍 on the split message after you pay.")
	return sb.String()
}
