package api

import (
	"context"
	"fmt"
	"strings"
)

// A receipt that doesn't match its order is kept on the order (Order.Receipt)
// with what the model read. A reply to the bot's message about it is read
// as a change to the order, with the mismatch in the model's context; after
// each change the kept receipt is matched again, so no photo is needed.

// receiptMismatch is how a receipt and an order differ.
type receiptMismatch struct {
	short []shortLine // order lines with fewer units on the receipt
	extra []string    // receipt units no order line took: "1x Foul with Hummus Sandwich"
}

// shortLine is an order line the receipt has found units of (fewer than Qty).
type shortLine struct {
	*combinedLine
	found int
}

func (s shortLine) String() string {
	return fmt.Sprintf("line %d: %s, %d in the order, %d on the receipt", s.N, s.Item, s.Qty, s.found)
}

func (mm *receiptMismatch) Error() string {
	var problems []string
	for _, s := range mm.short {
		problems = append(problems, s.String())
	}
	for _, e := range mm.extra {
		problems = append(problems, e+" only on the receipt")
	}
	return strings.Join(problems, "; ")
}

// receiptMismatched keeps r on o for a fix and says what doesn't match:
// 🤔 on the photo, and a message people can reply to.
func (svc *Service) receiptMismatched(ctx context.Context, photo Message, o *Order, r Receipt, lines []*combinedLine, mm *receiptMismatch) {
	pr := &PendingReceipt{Receipt: r, PhotoMsgID: photo.MsgID}
	pr.Receipt.Candidates = nil
	for _, c := range r.Candidates {
		if c.OrderLine >= 1 && c.OrderLine <= len(lines) {
			pr.Matches = append(pr.Matches, receiptMatch{Item: lines[c.OrderLine-1].key, ReceiptItem: c.ReceiptItem, SameItem: c.SameItem})
		}
	}
	pr.Mismatch.OnlyOnReceipt = mm.extra
	for _, s := range mm.short {
		pr.Mismatch.OnlyInOrder = append(pr.Mismatch.OnlyInOrder, s.String())
	}
	text := mismatchText(o, mm)
	svc.fail(ctx, photo, text)
	id, err := svc.msg.SendText(ctx, o.ChatID, text)
	if err != nil {
		svc.log.Error("send receipt mismatch failed", "order", o.ref(), "impact", "people only see 🤔 on the photo", "err", err)
	} else {
		pr.MsgID = id
		o.MsgIDs = append(o.MsgIDs, id) // a reply to it is about o
	}
	o.Receipt = pr
	svc.save(o)
}

// mismatchText says what is on the receipt but not in the order and the
// reverse, and how to fix it.
func mismatchText(o *Order, mm *receiptMismatch) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "That receipt doesn't match the %s order (%s), so nothing was priced.\n", o.Restaurant, o.InitiatorName)
	if len(mm.extra) > 0 {
		sb.WriteString("\nOn the receipt but not in the order:\n")
		for _, e := range mm.extra {
			fmt.Fprintf(&sb, "- %s\n", e)
		}
	}
	if len(mm.short) > 0 {
		sb.WriteString("\nIn the order but not on the receipt:\n")
		for _, s := range mm.short {
			fmt.Fprintf(&sb, "- %dx %s (%s)", s.Qty-s.found, s.Item, strings.Join(s.who, "; "))
			if s.found > 0 {
				fmt.Fprintf(&sb, ": %d in the order, %d on the receipt", s.Qty, s.found)
			}
			sb.WriteString("\n")
		}
	}
	fmt.Fprintf(&sb, "\nReply to this message to fix the order (\"the fries sandwich is Nabil's\", \"line 4 was only 1\"), or %s can type the prices (\"1 is 85, 2 is 15\", then \"total 612 delivery 25\").",
		o.InitiatorName)
	return sb.String()
}

// recheckReceipt matches o's kept receipt again after o changed. Lines keep
// the receipt items the model matched them to; a line named exactly like a
// receipt item (as a fix writes it) is that item.
func (svc *Service) recheckReceipt(ctx context.Context, o *Order) {
	pr := o.Receipt
	if pr == nil || !isActive(o) || len(o.Lines) == 0 {
		return
	}
	lines := o.combined()
	r := pr.Receipt
	r.Candidates = nil
	for _, c := range lines {
		for _, mt := range pr.Matches {
			if mt.Item == c.key {
				r.Candidates = append(r.Candidates, Candidate{OrderLine: c.N, ReceiptItem: mt.ReceiptItem, SameItem: mt.SameItem})
			}
		}
		for j, it := range r.Items {
			if c.key == norm(it.Official()) || c.key == norm(it.Name) {
				r.Candidates = append(r.Candidates, Candidate{OrderLine: c.N, ReceiptItem: j + 1, SameItem: true})
			}
		}
	}
	svc.log.Info("receipt matched again after a change", "order", o.ref(), "order_lines", len(lines))
	svc.applyReceipt(ctx, Message{ChatID: o.ChatID, MsgID: pr.PhotoMsgID}, o, r, lines, true)
}
