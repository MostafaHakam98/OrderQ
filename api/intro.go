package api

import (
	"context"
	"fmt"
)

// Name is what the bot calls itself.
const Name = "OrderQ"

// introText is posted once in each group, the first time the bot sees a
// message there.
func (svc *Service) introText() string {
	return fmt.Sprintf("👋 I'm %s. To start an order, mention me: \"@%s order from Costa, close in 30 min\". "+
		"I'll combine everyone's items, split the receipt, and remind whoever still owes. Message me privately for help.",
		Name, svc.username)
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

// introduce posts the intro in a group the bot hasn't introduced itself in.
func (svc *Service) introduce(ctx context.Context, chatID string) {
	if svc.introduced[chatID] {
		return
	}
	if err := svc.st.MarkIntroduced(chatID); err != nil {
		svc.log.Error("store: mark introduced failed", "impact", "intro not posted, will retry", "err", err)
		return
	}
	svc.introduced[chatID] = true
	svc.log.Info("introduced")
	svc.send(ctx, chatID, svc.introText())
}

// help answers a private message with what the bot does.
func (svc *Service) help(ctx context.Context, m Message) {
	svc.log.Info("sent help")
	svc.send(ctx, m.ChatID, svc.helpText())
}
