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

// helpText answers any private message.
func (svc *Service) helpText() string {
	return fmt.Sprintf(`%[1]s collects your group's food order and splits the bill.

• Start an order: post a list with a cutoff, e.g. "Costa order cutoff 9:20:" and the items below it, or "@%[2]s order from Lamada, close in 30 min"
• Change your items: "add 1 pepsi for me", "remove my fries", "2 batates for omar"
• Close it: the person who started the order says "close it, I'm ordering"
• Split the bill: post a photo of the receipt
• Mark yourself paid: react 👍 to the split or to a reminder
• Link your name: "@%[2]s I'm marven"
• Save your InstaPay link: post your ipn.eg link

Unpaid shares get one reminder a day. English, Arabic and Franco all work.`, Name, svc.username)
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
