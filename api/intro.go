package api

import (
	"context"
	"fmt"
	"strings"
)

// Name is what the bot calls itself.
const Name = "Qcrumb"

// boldName is Name as WhatsApp shows it in bold, for the bot's own messages.
const boldName = "*" + Name + "*"

// introText is posted when someone asks the bot to introduce itself: what
// it does, then the rules (helpText).
func (svc *Service) introText() string {
	return fmt.Sprintf("👋 I'm %s. I combine everyone's items, split the receipt, and remind whoever still owes.\n\n", boldName) +
		svc.helpText()
}

// helpText answers any private message: the few rules that make orders work
// (docs/how-to-order.md is the long version).
func (svc *Service) helpText() string {
	return fmt.Sprintf(`%s in 3 lines:
1. Start by mentioning me: "@%s order from baraka, cutoff 2pm"
2. Reply to the order (its first message or anyone's items) with yours, quantity first: "2x 3 strips spicy". For someone else: "1x ranch sauce (hussein)"
3. Different options, different lines: "1x 5 strips" and "1x 5 strips spicy"

🔒 closes it, 👍 on the split means paid.`, boldName, svc.username)
}

// tipsText is posted for "@Qcrumb tips": habits that keep the receipt
// matching what people wrote.
func tipsText() string {
	return fmt.Sprintf(`💡 %s tips:
- Always reply in the order's thread (the order or anyone's items) with only your items, not the whole list: it makes matching predictable
- Quantity first with an x: "2x 3 strips"
- Same item, different options? Write each on its own line: "1x 5 strips" and "1x 5 strips spicy", not "2x 5 strips, one spicy"
- Options go in the item, not the names: "1x 5 strips spicy (hussein)"
- Spell names the same way every time
- Write items as the menu names them
- Everything on the receipt should be in the order, nothing more, nothing less
- Change only your own items: "remove my ranch", "make mine 2"
- In two orders? Reply to the right one with the receipt
- 👍 the split once you've paid`, boldName)
}

// handleIntroRequest posts the intro when m is exactly "@Qcrumb introduce
// yourself", or the tips for "@Qcrumb tips". It reports whether it handled m.
func (svc *Service) handleIntroRequest(ctx context.Context, m Message) bool {
	if !m.MentionsBot || m.ImageID != "" {
		return false
	}
	var words []string
	for _, w := range strings.Fields(m.Text) {
		if !strings.HasPrefix(w, "@") { // the mention itself
			words = append(words, w)
		}
	}
	switch phraseKey(strings.Join(words, " ")) {
	case "introduce yourself":
		svc.log.Info("introduced")
		svc.send(ctx, m.ChatID, svc.introText())
	case "tips":
		svc.log.Info("sent tips")
		svc.send(ctx, m.ChatID, tipsText())
	default:
		return false
	}
	return true
}

// help answers a private message with what the bot does, and how to have a
// payment reminder posted (see handleAskRemind).
func (svc *Service) help(ctx context.Context, m Message) {
	svc.log.Info("sent help")
	svc.send(ctx, m.ChatID, svc.helpText()+"\n\nPeople still owe you? Send me \"remind\" here and I'll remind them in the group (once an hour).")
}
