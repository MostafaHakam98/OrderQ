package api

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// This file reads, without the LLM, the short messages that move an order's
// cutoff ("Cutoff 2pm") or close it ("Ha order now", "🔒🔒").
//
// Cutoffs are soft: people keep adding after the time they wrote, and the
// person ordering closes the order when they actually order. So an order
// closes when its initiator says so, or by itself closeGrace after the cutoff.

// closeGrace is how long after its cutoff an order the initiator hasn't
// closed stays open.
const closeGrace = 30 * time.Minute

var cutoffMsgRe = regexp.MustCompile(`(?i)^\s*(?:` + cutoffWords + `|deadline|last\s+call)\s*[:\-]?\s*(?:at\s+)?(.{1,20}?)[\s.!]*$`)

// closeWords say "I'm ordering now"; closeFiller may surround them.
var (
	closeWords = map[string]bool{
		"ordered": true, "order": true, "ordering": true, "talabt": true, "talabna": true, "tlbt": true,
		"closed": true, "close": true, "closing": true, "khalas": true, "5alas": true, "locked": true, "lock": true,
	}
	closeFiller = map[string]bool{
		"ha": true, "h": true, "now": true, "dlw2ty": true, "delwa2ty": true, "dlwa2ty": true, "el": true, "ana": true,
		"ya": true, "guys": true, "shabab": true, "it": true, "the": true, "i": true, "im": true, "m": true, "am": true,
		"ok": true, "okay": true, "yalla": true, "is": true, "and": true, "w": true, "khalas": true,
	}
)

// isCloseMessage says whether text only says the order is being placed:
// "🔒🔒", "Ha order now", "ordered", "khalas talabt".
func isCloseMessage(text string) bool {
	if strings.Contains(text, "🔒") && strings.Trim(text, "🔒 ‍️") == "" {
		return true
	}
	words := strings.Fields(phraseKey(text))
	if len(words) == 0 || len(words) > 5 {
		return false
	}
	found := false
	for _, w := range words {
		switch {
		case closeWords[w]:
			found = true
		case !closeFiller[w]:
			return false
		}
	}
	return found
}

// handleCutoff handles "Cutoff 2:10" / "cutoff 2pm" / "deadline in 10 mins":
// it moves the cutoff of the sender's open order, or of the only open order.
// It reports whether it handled m.
func (svc *Service) handleCutoff(ctx context.Context, m Message) bool {
	p := cutoffMsgRe.FindStringSubmatch(m.Text)
	if p == nil || m.ImageID != "" {
		return false
	}
	w, at := parseWhen(m.Text, svc.now(), svc.loc)
	if !w.OK {
		return false
	}
	o := svc.ownOpenOrder(m)
	if o == nil {
		if open := svc.ordersIn(m.ChatID, isOpen); len(open) == 1 {
			o = open[0]
		}
	}
	if o == nil {
		svc.log.Debug("cutoff with no order to set it on")
		return true
	}
	o.ClosesAt = at
	svc.save(o)
	svc.log.Info("cutoff set", "order", o.ref(), "closes", at, "via", "message")
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	return true
}

// handleCloseWords closes the sender's open order when they say they are
// ordering ("Ha order now", "🔒"). It reports whether it handled m.
func (svc *Service) handleCloseWords(ctx context.Context, m Message) bool {
	if m.ImageID != "" || !isCloseMessage(m.Text) {
		return false
	}
	o := svc.ownOpenOrder(m)
	if o == nil {
		return false
	}
	if len(o.Lines) == 0 {
		svc.fail(ctx, m, "The "+o.Restaurant+" order is empty.")
		return true
	}
	svc.close(ctx, o, "initiator")
	return true
}

// ownOpenOrder is the open order m's sender started: the one m replies to,
// else their only one.
func (svc *Service) ownOpenOrder(m Message) *Order {
	mine := svc.ordersIn(m.ChatID, func(o *Order) bool { return isOpen(o) && o.InitiatorID == m.From.ID })
	if o := byReply(m, mine); o != nil {
		return o
	}
	if len(mine) == 1 {
		return mine[0]
	}
	return nil
}
