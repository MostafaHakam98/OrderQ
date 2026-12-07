package api

import (
	"context"
	"fmt"
	"strings"
)

// Name is what the bot calls itself.
const Name = "OrderQ"

// introText is posted when someone asks the bot to introduce itself: what
// it does, then the rules (helpText).
func (svc *Service) introText() string {
	return fmt.Sprintf("👋 I'm %s. I combine everyone's items, split the receipt, and remind whoever still owes.\n\n", Name) +
		svc.helpText()
}

// helpText answers any private message: the few rules that make orders work
// (docs/how-to-order.md is the long version).
func (svc *Service) helpText() string {
	return fmt.Sprintf(`%s in 3 lines:
1. Start by mentioning me: "@%s order from baraka, cutoff 2pm"
2. Reply to the order (its first message or anyone's items) with yours, quantity first: "2x 3 strips spicy". For someone else: "1x ranch sauce (hussein)"
3. Different options, different lines: "1x 5 strips" and "1x 5 strips spicy"

🔒 closes it, 👍 on the split means paid.`, Name, svc.username)
}

// handleIntroRequest posts the intro when m is exactly "@OrderQ introduce
// yourself". It reports whether it handled m.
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
	if phraseKey(strings.Join(words, " ")) != "introduce yourself" {
		return false
	}
	svc.log.Info("introduced")
	svc.send(ctx, m.ChatID, svc.introText())
	return true
}

// help answers a private message with what the bot does.
func (svc *Service) help(ctx context.Context, m Message) {
	svc.log.Info("sent help")
	svc.send(ctx, m.ChatID, svc.helpText())
}
