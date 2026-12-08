package api

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The bot reads lists however people write them, but some ways make it
// guess. When someone's list made it guess, it tells them privately, once per
// kind of tip, how to write it next time: the group sees nothing, and nobody
// gets the same tip twice. That slowly moves the group to lists the bot reads
// for sure, without anyone reading a guide.

// Kinds of tips.
const (
	tipOptions  = "options"  // "(hussein(spicy))": an option inside the names
	tipQuantity = "quantity" // "5 strips (hossam)": a number without an x
	tipHeader   = "header"   // a whole list reposted without its first line or a reply
)

var bareQtyRe = regexp.MustCompile(`^\d{1,2}\s+\p{L}`)

// listTip is the tip a list's lines call for, or "".
func listTip(raws []string) string {
	quantity := false
	for _, raw := range raws {
		s := strings.TrimSpace(strings.TrimLeft(clean(raw), "-•*·–— "))
		if strings.Count(s, "(") > 1 {
			return tipOptions
		}
		if m := namesRe.FindStringSubmatch(s); m != nil {
			for _, n := range nameSepRe.Split(m[2], -1) {
				words := strings.Fields(phraseKey(n))
				if len(words) > 1 && slices.ContainsFunc(words, func(w string) bool { return optionWords[w] }) {
					return tipOptions
				}
			}
		}
		if !qtyRe.MatchString(s) && bareQtyRe.MatchString(s) {
			quantity = true
		}
	}
	if quantity {
		return tipQuantity
	}
	return ""
}

func tipText(kind, restaurant string) string {
	switch kind {
	case tipOptions:
		return fmt.Sprintf(`💡 %s tip for next time: put options like spicy in the item, on a line of their own: "1x 5 strips spicy (hussein)", not inside the names. That's what makes the receipt match. Your %s order was still added.`, boldName, restaurant)
	case tipQuantity:
		return fmt.Sprintf(`💡 %s tip for next time: put the quantity first, with an x: "2x ranch sauce (hussein, amged)". Without the x, a number that is part of a name ("3 strips") can be read as a quantity. Your %s order was still added.`, boldName, restaurant)
	case tipHeader:
		return fmt.Sprintf(`💡 %s tip for next time: reply to the %s order with just your items ("2x 3 strips spicy"), so it's clear which order they're for. Your list was still added.`, boldName, restaurant)
	}
	return ""
}

// tip sends m's sender the tip kind privately, unless they had it already.
func (svc *Service) tip(ctx context.Context, m Message, kind, restaurant string) {
	id := m.From.ID
	if kind == "" || id == "" || isDevAccount(id) {
		return
	}
	sent, err := svc.st.TipsSent(id)
	if err != nil || slices.Contains(sent, kind) {
		return
	}
	if err := svc.st.MarkTip(id, kind); err != nil {
		svc.log.Error("store: mark tip failed", "impact", "tip not sent", "err", err)
		return
	}
	if _, err := svc.msg.SendText(ctx, id, tipText(kind, restaurant)); err != nil {
		// Telegram bots can only write to people who started them.
		svc.log.Debug("tip not delivered", "tip", kind, "err", err)
		return
	}
	svc.log.Info("tip sent privately", "tip", kind, "account", id)
}
