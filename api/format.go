package api

import (
	"fmt"
	"strings"
	"time"
)

// people counts who is in o.
func people(o *Order, resolve resolver) int {
	seen := map[string]bool{}
	for _, l := range o.Lines {
		if len(l.Names) == 0 {
			seen[personKey(l.OwnerID, l.OwnerName)] = true
		}
		for _, n := range l.Names {
			seen[personKey(resolve(n.Name), n.Name)] = true
		}
	}
	return len(seen)
}

func writeLines(sb *strings.Builder, o *Order) {
	for _, c := range o.combined() {
		fmt.Fprintf(sb, "%d. %dx %s (%s)\n", c.N, c.Qty, c.Item, strings.Join(c.who, "; "))
	}
}

// listFooter ends the running list. parseList drops it when someone copies
// the list to repost it anyway.
const listFooter = `Reply to this with your items: "2x 3 strips spicy".`

// listText is the running list of an open order, written the way items
// should be written (quantity first, options in the item), so people see the
// format. Reposting a copy of it still works, but isn't what it asks for.
func listText(o *Order, loc *time.Location) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Order %s cutoff %s\n", o.Restaurant, o.ClosesAt.In(loc).Format("15:04"))
	for _, c := range o.combined() {
		var who []string
		for _, l := range c.lines {
			who = append(who, l.who())
		}
		fmt.Fprintf(&sb, "- %dx %s (%s)\n", c.Qty, c.Item, strings.Join(who, ", "))
	}
	sb.WriteString("\n" + listFooter)
	return sb.String()
}

// doneText is sent privately to the initiator of an order only they ordered
// in, instead of the summary: there is nothing to split.
func doneText(o *Order) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Your %s order closed with only your items, so there's nothing to split:\n", o.Restaurant)
	writeLines(&sb, o)
	return strings.TrimRight(sb.String(), "\n")
}

func summaryText(o *Order, resolve resolver) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s order closed (%d people)\n", o.Restaurant, people(o, resolve))
	writeLines(&sb, o)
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
// they sent one. debtor names whoever still owes (paid shares show the name
// as written).
func splitText(o *Order, payLink string, debtor func(*Share) string) string {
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
		mark, who := "•", s.Name
		if s.Paid {
			mark = "✓"
		} else {
			who = debtor(s)
		}
		fmt.Fprintf(&sb, "%s %s: %s", mark, who, egp(s.Amount))
		if s.Paid {
			sb.WriteString(" (paid)")
		}
		sb.WriteString("\n")
	}
	if len(o.Unlisted) > 0 {
		fmt.Fprintf(&sb, "\nNot in the chat, put on %s:\n", o.InitiatorName)
		for _, n := range o.Unlisted {
			fmt.Fprintf(&sb, "- %s\n", n)
		}
	}
	if len(o.Notes) > 0 {
		sb.WriteString("\nNot as ordered:\n")
		for _, n := range o.Notes {
			fmt.Fprintf(&sb, "- %s\n", n)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// reminderText is the payment reminder of one order: who still owes on it
// and how much, then who to transfer the money to (its initiator, payee) and
// their payment link when saved:
//
//	Payment reminder: Lamada
//	• @ouf: 50.00
//	• Marven Fawzy: 50.00
//
//	Transfer to @aloush
//	Pay here: https://ipn.eg/S/aloush/instapay/abc123
//	React 👍 here after you pay.
//
// A person with several unpaid shares of the order (their own, and a written
// name linked to them later) gets one line with the sum. debtor names a
// person who owes (a mention when possible). It returns the unpaid shares it
// listed.
func reminderText(o *Order, payee string, debtor func(*Share) string, payLink string) (string, []*Share) {
	owed := map[string]int64{}
	who := map[string]string{}
	var keys []string
	var listed []*Share
	for _, s := range o.Shares {
		if s.Paid {
			continue
		}
		if _, ok := owed[s.Key]; !ok {
			keys = append(keys, s.Key)
			who[s.Key] = debtor(s)
		}
		owed[s.Key] += s.Amount
		listed = append(listed, s)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Payment reminder: %s\n", o.Restaurant)
	for _, k := range keys {
		fmt.Fprintf(&sb, "• %s: %s\n", who[k], egp(owed[k]))
	}
	fmt.Fprintf(&sb, "\nTransfer to %s\n", payee)
	if payLink != "" {
		fmt.Fprintf(&sb, "Pay here: %s\n", payLink)
	}
	sb.WriteString("React 👍 here after you pay.")
	return sb.String(), listed
}
