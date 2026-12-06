package api

import (
	"context"
	"regexp"
	"strings"
)

// A payment link is an InstaPay link (https://ipn.eg/S/<handle>/instapay/<code>)
// someone posts so others can pay them, often inside InstaPay's own share
// text. The bot keeps one per person per chat, reacts 💳 to say so, and shows
// it wherever that person is owed money: the split, payment reminders and
// Instapay reminders. Only these links are kept: not @instapay addresses,
// wallet numbers or other text.

// ReactSaved is the reaction on a message whose payment link the bot saved.
const ReactSaved = "💳"

var (
	payLinkRe    = regexp.MustCompile(`(?i)(?:https?://)?ipn\.eg/S/([A-Za-z0-9._-]+)/instapay/([A-Za-z0-9]+)`)
	forgetLinkRe = regexp.MustCompile(`(?i)^\s*forget\s+my\s+(?:payment\s+|instapay\s+)?link\s*[.!]?\s*$`)
)

// findPayLink is the first InstaPay link in text, in one canonical form, or "".
func findPayLink(text string) string {
	p := payLinkRe.FindStringSubmatch(text)
	if p == nil {
		return ""
	}
	return "https://ipn.eg/S/" + p[1] + "/instapay/" + p[2]
}

// handlePayLink handles "forget my link" and messages with a payment link.
// The link belongs to the sender, or to the person the message mentions
// ("@ouf's link: …"). It reports whether it handled m; a message that is also
// an Instapay request ("Instapay 50 https://ipn.eg/…") is left for that, after
// the link is saved, and then gets the 💳 too.
func (svc *Service) handlePayLink(ctx context.Context, m Message) bool {
	if forgetLinkRe.MatchString(m.Text) {
		if err := svc.st.DeletePayLink(m.ChatID, m.From.ID); err != nil {
			svc.log.Error("store: delete payment link failed", "impact", "link still shown", "err", err)
			svc.fail(ctx, m, "I couldn't forget your link. Please try again.")
			return true
		}
		svc.log.Info("payment link forgotten", "account", m.From.ID)
		svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
		return true
	}
	link := findPayLink(m.Text)
	if link == "" {
		return false
	}
	owner := m.From
	if p, ok := svc.mentioned(m); ok {
		if p.ID == "" {
			svc.fail(ctx, m, "I don't know who @"+p.Username+" is yet, so I didn't save the link. They can send it themselves.")
			return true
		}
		owner = p
	}
	if err := svc.st.SavePayLink(m.ChatID, owner.ID, link); err != nil {
		svc.log.Error("store: save payment link failed", "impact", "link not saved", "err", err)
		svc.fail(ctx, m, "I couldn't save that link. Please send it again.")
		return true
	}
	svc.log.Info("payment link saved", "account", owner.ID, "for_sender", owner.ID == m.From.ID)
	svc.refreshSplits(ctx, m.ChatID, owner.ID)
	svc.handleInstapay(ctx, m) // "Instapay 50 https://ipn.eg/…" is also a request
	svc.react(ctx, m.ChatID, m.MsgID, ReactSaved)
	return true
}

// payLink is account id's payment link in a chat, or "".
func (svc *Service) payLink(chatID, accountID string) string {
	if accountID == "" {
		return ""
	}
	links, err := svc.st.PayLinks(chatID)
	if err != nil {
		svc.log.Error("store: load payment links failed", "impact", "messages show no payment link", "err", err)
	}
	return links[accountID]
}

// splitText is the split message of o, with its initiator's payment link.
func (svc *Service) splitText(o *Order) string {
	return splitText(o, svc.payLink(o.ChatID, o.InitiatorID))
}

// refreshSplits re-edits the split messages, still collecting payments, of
// orders accountID started in a chat, so they show the link just saved.
func (svc *Service) refreshSplits(ctx context.Context, chatID, accountID string) {
	for _, o := range svc.orders {
		if o.ChatID != chatID || o.InitiatorID != accountID || o.Status != StatusSplit || !owes(o) {
			continue
		}
		if err := svc.msg.EditText(ctx, o.ChatID, o.SplitMsgID, svc.splitText(o)); err != nil {
			svc.log.Error("edit split failed", "order", o.ref(), "impact", "split message has no payment link", "err", err)
		}
	}
}

// payLinesText lists the payment links of whoever is owed money, once each:
//
//	Pay here:
//	• Islam: https://ipn.eg/S/islam/instapay/abc123
func payLinesText(names []string, links []string) string {
	if len(names) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\nPay here:\n")
	for i, n := range names {
		sb.WriteString("• " + n + ": " + links[i] + "\n")
	}
	return sb.String()
}
