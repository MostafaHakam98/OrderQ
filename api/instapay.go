package api

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An Instapay request is a message like "Instapay 50 please 🍩" or
// "Instapay @youssef_ouf ya shbab": someone asking the group to pay them (or
// the person mentioned). The bot reminds the group with the payment reminders
// (see reminderWindows), once the request is requestWait old, until the payee
// reacts 👍 to the request or to one of the reminders. The person who sent it
// can close it the same way. Once the bot is in a group, it is the one
// reminding: nobody else needs to.
const requestWait = 2 * time.Hour

var (
	instapayRe = regexp.MustCompile(`(?i)^\s*(?:insta\s*pay|انستا\s*باي)(?:$|[^\p{L}\p{N}])`)
	addressRe  = regexp.MustCompile(`\S+@\S+`) // name@instapay, emails

	amountRe     = regexp.MustCompile(`\d+(?:[.,]\d{1,2})?`)
	arabicDigits = strings.NewReplacer("٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4", "٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9")
)

// Request is an Instapay request. It is stored as JSON and deleted when closed.
// It keeps only what the reminders need, not the message text.
type Request struct {
	ID        int64     `json:"-"`
	ChatID    string    `json:"chat_id"`
	MsgID     string    `json:"msg_id"`
	SenderID  string    `json:"sender_id"`
	Sender    string    `json:"sender"`
	Payee     Member    `json:"payee"`            // who gets paid and closes it
	Amount    int64     `json:"amount,omitempty"` // piasters; 0 = not given
	CreatedAt time.Time `json:"created_at"`
	Reminders []string  `json:"reminders,omitempty"` // msg ids of the bot's reminders
}

// handleInstapay starts a request if m is one. It reports whether it was.
func (svc *Service) handleInstapay(ctx context.Context, m Message) bool {
	text := arabicDigits.Replace(m.Text)
	if !instapayRe.MatchString(text) {
		return false
	}
	payee, mentioned := svc.mentioned(m)
	if !mentioned {
		payee = m.From
	}
	r := &Request{ChatID: m.ChatID, MsgID: m.MsgID, SenderID: m.From.ID, Sender: m.From.Name, Payee: payee,
		CreatedAt: svc.now()}
	// The amount is the first number outside links, addresses and mentions
	// (an InstaPay link like ipn.eg/S/ouf99/… has digits too).
	rest := atUsernameRe.ReplaceAllString(addressRe.ReplaceAllString(payLinkRe.ReplaceAllString(text, ""), ""), "")
	if a := amountRe.FindString(rest); a != "" {
		if v, err := strconv.ParseFloat(strings.Replace(a, ",", ".", 1), 64); err == nil {
			r.Amount = piasters(v)
		}
	}
	svc.requests = append(svc.requests, r)
	svc.saveRequest(r)
	svc.log.Info("instapay request opened", "request", r.ID, "payee_mentioned", mentioned, "has_amount", r.Amount > 0)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	return true
}

// remindRequests posts the reminders of one chat's requests that are at
// least requestWait old, with the scheduled payment reminders.
func (svc *Service) remindRequests(ctx context.Context, chatID string, now time.Time) {
	for _, r := range svc.requests {
		if r.ChatID == chatID && !now.Before(r.CreatedAt.Add(requestWait)) {
			svc.sendRequestReminder(ctx, r)
		}
	}
}

// remindRequestsNow posts every request reminder for one chat now, without
// waiting for requestWait (the dev "remind" command). It reports whether it sent any.
func (svc *Service) remindRequestsNow(ctx context.Context, chatID string) bool {
	sent := false
	for _, r := range svc.requests {
		if r.ChatID != chatID {
			continue
		}
		svc.sendRequestReminder(ctx, r)
		sent = true
	}
	return sent
}

// sendRequestReminder posts a reminder that mentions the payee and everyone
// in the chat, as far as the platform can.
func (svc *Service) sendRequestReminder(ctx context.Context, r *Request) {
	who, ids := atName(r.Payee), []string(nil)
	if r.Payee.ID != "" {
		who, ids = svc.msg.MentionText(r.Payee), []string{r.Payee.ID}
	}
	if who == "" { // a mention the bot couldn't read
		who = "the person " + r.Sender + " mentioned"
	}
	id, err := svc.msg.SendMentions(ctx, r.ChatID, requestText(r, who, svc.payLinks(r.ChatID)[r.Payee.ID]), ids, true)
	if err != nil {
		svc.log.Error("send instapay reminder failed", "request", r.ID, "chat", r.ChatID, "impact", "reminder skipped until the next payment reminder", "err", err)
		return
	}
	r.Reminders = append(r.Reminders, id)
	svc.saveRequest(r)
	svc.log.Info("instapay reminder sent", "request", r.ID, "chat", r.ChatID, "reminder_msg", id, "count", len(r.Reminders))
}

// closeRequest closes the request a 👍 is on, if the reaction is from its
// payee or sender. It reports whether the reaction was on a request.
func (svc *Service) closeRequest(r Reaction) bool {
	if r.Emoji != ReactOK || !r.Added {
		return false
	}
	for i, q := range svc.requests {
		if q.ChatID != r.ChatID || (q.MsgID != r.MsgID && !slices.Contains(q.Reminders, r.MsgID)) {
			continue
		}
		if r.From.ID != q.SenderID && !q.isPayee(r.From) {
			svc.log.Debug("thumbs-up on request from someone else, ignored", "request", q.ID, "from", r.From.ID)
			return true
		}
		if err := svc.st.DeleteRequest(q.ID); err != nil {
			svc.log.Error("store: delete request failed", "request", q.ID, "impact", "request stays open, reminders continue", "err", err)
			return true
		}
		svc.requests = append(svc.requests[:i], svc.requests[i+1:]...)
		svc.log.Info("instapay request closed", "request", q.ID, "reminders_sent", len(q.Reminders))
		return true
	}
	return false
}

func (q *Request) isPayee(m Member) bool {
	return (q.Payee.ID != "" && q.Payee.ID == m.ID) ||
		(q.Payee.Username != "" && strings.EqualFold(q.Payee.Username, m.Username))
}

func (svc *Service) saveRequest(r *Request) {
	data, err := json.Marshal(r)
	if err != nil {
		svc.log.Error("marshal request failed", "request", r.ID, "impact", "change not saved", "err", err)
		return
	}
	id, err := svc.st.SaveRequest(r.ID, r.ChatID, data)
	if err != nil {
		svc.log.Error("store: save request failed", "request", r.ID, "impact", "change lost on restart", "err", err)
		return
	}
	r.ID = id
}

func (svc *Service) loadRequests() error {
	stored, err := svc.st.LoadRequests()
	if err != nil {
		return err
	}
	for id, data := range stored {
		r := &Request{}
		if err := json.Unmarshal(data, r); err != nil {
			svc.log.Error("stored request unreadable, skipped", "request", id, "err", err)
			continue
		}
		r.ID = id
		svc.requests = append(svc.requests, r)
	}
	return nil
}

// requestText is the reminder. who is how the text names the payee, e.g.
//
//	@all Instapay reminder: 50.00 EGP to @abdallah.
//	@abdallah, react 👍 here once everyone has paid.
func requestText(r *Request, who, link string) string {
	amount := ""
	if r.Amount > 0 {
		amount = egp(r.Amount) + " EGP "
	}
	text := fmt.Sprintf("@all Instapay reminder: %sto %s.\n%s, react 👍 here once everyone has paid.", amount, who, who)
	if link != "" {
		text += "\nPay here: " + link
	}
	return text
}
