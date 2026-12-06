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

// splitText is the split message; payLink is the initiator's payment link, if
// they sent one.
func splitText(o *Order, payLink string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s split: total %s EGP", o.Restaurant, egp(o.Total))
	if o.Delivery > 0 {
		fmt.Fprintf(&sb, " (delivery/tip %s, split equally)", egp(o.Delivery))
	}
	if payLink != "" {
		fmt.Fprintf(&sb, "\nPay %s here: %s", o.InitiatorName, payLink)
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
// (its initiator); debtor names a person who owes (a mention when possible).
// Shares of the same account are listed together. It returns the unpaid
// shares it listed.
// payLink is the payment link of whoever an order's money goes to, or "".
func reminderText(orders []*Order, payee func(*Order) string, debtor func(*Share) string, payLink func(*Order) string) (string, []*Share) {
	var payees, links []string
	seenPayee := map[string]bool{}
	var keys []string
	lines := map[string][]string{}
	who := map[string]string{}
	var listed []*Share
	for _, o := range orders {
		for _, s := range o.Shares {
			if s.Paid {
				continue
			}
			k := s.Key
			if s.AccountID != "" {
				k = "a:" + s.AccountID
			}
			if _, ok := lines[k]; !ok {
				keys = append(keys, k)
				who[k] = debtor(s)
			}
			lines[k] = append(lines[k], fmt.Sprintf("%s to %s (%s)", egp(s.Amount), payee(o), o.Restaurant))
			listed = append(listed, s)
			if l := payLink(o); l != "" && !seenPayee[o.InitiatorID] {
				seenPayee[o.InitiatorID] = true
				payees, links = append(payees, payee(o)), append(links, l)
			}
		}
	}
	var sb strings.Builder
	sb.WriteString("Payment reminder\n")
	for _, k := range keys {
		fmt.Fprintf(&sb, "\n%s:\n• %s\n", who[k], strings.Join(lines[k], "\n• "))
	}
	sb.WriteString(payLinesText(payees, links))
	sb.WriteString("\nReact 👍 here after you pay: it marks everything under your name as paid.")
	return sb.String(), listed
}

// shareName is a share's @username when known, else its written name.
func shareName(s *Share) string {
	if s.Username != "" {
		return "@" + s.Username
	}
	return s.Name
}
