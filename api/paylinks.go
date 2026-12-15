package api

import (
	"context"
	"regexp"
)

// A payment link is an InstaPay link (https://ipn.eg/S/<handle>/instapay/<code>)
// someone posts so others can pay them, often inside InstaPay's own share
// text. The bot keeps one per person per chat, reacts 💳 to say so, and shows
// it wherever that person is owed money: the split, payment reminders and
// Instapay reminders. Only these links are kept: not @instapay addresses,
// wallet numbers or other text.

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
// the link is saved, and then gets the 💳 too. A photo with a link is a
// receipt as well (receiptWithLink).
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
	if m.ImageID != "" {
		svc.receiptWithLink(ctx, m, link)
		return true
	}
	if svc.savePayLink(ctx, m, link) {
		svc.handleInstapay(ctx, m) // "Instapay 50 https://ipn.eg/…" is also a request
		svc.react(ctx, m.ChatID, m.MsgID, ReactSaved)
	}
	return true
}

// receiptWithLink handles a photo captioned with a payment link: a receipt
// with the link of whoever paid the restaurant. A link already saved as
// someone else's names them: they ordered, so they become the order's
// initiator and get paid. Otherwise the link is saved as the sender's (or the
// mentioned person's), as without a photo. The photo is read as a receipt
// either way.
func (svc *Service) receiptWithLink(ctx context.Context, m Message, link string) {
	if owner := svc.linkOwner(m.ChatID, link); owner != "" && owner != m.From.ID {
		p := svc.member(m.ChatID, owner)
		if p.Name == "" {
			p.Name = linkHandle(link)
		}
		m.payee = &p
		svc.log.Info("receipt with someone else's payment link", "account", owner)
	} else if svc.savePayLink(ctx, m, link) {
		svc.react(ctx, m.ChatID, m.MsgID, ReactSaved) // replaced by the receipt's reaction
	}
	svc.handleImage(ctx, m, nil)
}

// linkOwner is the account whose saved payment link in a chat is link, or "".
func (svc *Service) linkOwner(chatID, link string) string {
	for id, l := range svc.payLinks(chatID) {
		if l == link {
			return id
		}
	}
	return ""
}

// linkHandle is the InstaPay handle in a payment link ("youssef_ouf").
func linkHandle(link string) string {
	if p := payLinkRe.FindStringSubmatch(link); p != nil {
		return p[1]
	}
	return ""
}

// savePayLink saves link as the sender's, or as the person m mentions ("@ouf's
// link: …"), and shows it on their splits. It reports whether it saved it;
// if not, m was told why.
func (svc *Service) savePayLink(ctx context.Context, m Message, link string) bool {
	owner := m.From
	if p, ok := svc.mentioned(m); ok {
		if p.ID == "" {
			svc.fail(ctx, m, "I don't know who @"+p.Username+" is yet, so I didn't save the link. They can send it themselves.")
			return false
		}
		owner = p
	}
	if err := svc.st.SavePayLink(m.ChatID, owner.ID, link); err != nil {
		svc.log.Error("store: save payment link failed", "impact", "link not saved", "err", err)
		svc.fail(ctx, m, "I couldn't save that link. Please send it again.")
		return false
	}
	svc.log.Info("payment link saved", "account", owner.ID, "for_sender", owner.ID == m.From.ID)
	svc.refreshSplits(ctx, m.ChatID, owner.ID)
	return true
}

// payLinks is account id -> payment link in a chat. On a store error it
// logs and returns none.
func (svc *Service) payLinks(chatID string) map[string]string {
	links, err := svc.st.PayLinks(chatID)
	if err != nil {
		svc.log.Error("store: load payment links failed", "impact", "messages show no payment link", "err", err)
		return map[string]string{}
	}
	return links
}

// splitText is the split message of o, with its initiator's payment link,
// and the accounts it mentions: everyone who still owes and has one.
func (svc *Service) splitText(o *Order) (string, []string) {
	var ids []string
	return splitText(o, svc.payLinks(o.ChatID)[o.InitiatorID], svc.shareMention(o, &ids)), ids
}

// refreshSplits re-edits the split messages, still collecting payments, of
// orders accountID started in a chat, so they show the link just saved.
func (svc *Service) refreshSplits(ctx context.Context, chatID, accountID string) {
	for _, o := range svc.ordersIn(chatID, owes) {
		if o.InitiatorID != accountID {
			continue
		}
		svc.showSplit(ctx, o, "split message has no payment link")
	}
}
