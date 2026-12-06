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
// the person mentioned). The bot reminds the group every requestEvery, during
// the day, until the payee reacts 👍 to the request or to one of the
// reminders. The person who sent it can close it the same way.
const (
	requestEvery    = 3 * time.Hour
	requestDayStart = 10 // reminders only between 10:00 and 22:00, Cairo time
	requestDayEnd   = 22
)

var (
	instapayRe = regexp.MustCompile(`(?i)^\s*(?:insta\s*pay|انستا\s*باي)(?:$|[^\p{L}\p{N}])`)
	// A mention, not the "@" inside an address like mennawaleedd@instapay.
	atUsernameRe = regexp.MustCompile(`(?:^|[^\w.@])@([A-Za-z0-9_]{3,32})`)
	addressRe    = regexp.MustCompile(`\S+@\S+`) // name@instapay, emails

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
	NextAt    time.Time `json:"next_at"`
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
	r.NextAt = svc.requestTime(r.CreatedAt.Add(requestEvery))
	svc.requests = append(svc.requests, r)
	svc.saveRequest(r)
	svc.log.Info("instapay request opened", "request", r.ID, "payee_mentioned", mentioned, "has_amount", r.Amount > 0, "next_at", r.NextAt)
	svc.react(ctx, m.ChatID, m.MsgID, ReactOK)
	return true
}

// mentioned is the first person m mentions, other than the bot: one the
// platform reported, else a Telegram-style @username, matched to a member the
// bot has seen when it can.
func (svc *Service) mentioned(m Message) (Member, bool) {
	if len(m.Mentions) > 0 {
		p := m.Mentions[0]
		if seen, ok := svc.members[m.ChatID][p.ID]; ok && p.ID != "" {
			return seen, true
		}
		return p, true
	}
	for _, s := range atUsernameRe.FindAllStringSubmatch(m.Text, -1) {
		u := s[1]
		if strings.EqualFold(u, svc.username) {
			continue
		}
		for _, seen := range svc.members[m.ChatID] {
			if strings.EqualFold(seen.Username, u) {
				return seen, true
			}
		}
		return Member{Username: u}, true
	}
	return Member{}, false
}

// requestTime moves t into reminder hours: a time at night becomes 10:00.
func (svc *Service) requestTime(t time.Time) time.Time {
	l := t.In(svc.loc)
	start := time.Date(l.Year(), l.Month(), l.Day(), requestDayStart, 0, 0, 0, svc.loc)
	switch {
	case l.Hour() < requestDayStart:
		return start
	case l.Hour() >= requestDayEnd:
		return start.AddDate(0, 0, 1)
	}
	return t
}

// remindRequests posts the reminders that are due.
func (svc *Service) remindRequests(ctx context.Context, now time.Time) {
	for _, r := range svc.requests {
		if now.Before(r.NextAt) {
			continue
		}
		r.NextAt = svc.requestTime(now.Add(requestEvery))
		svc.sendRequestReminder(ctx, r)
		svc.saveRequest(r) // NextAt, even if sending failed
	}
}

// remindRequestsNow posts every request reminder for one chat now, without
// moving the schedule (the dev "remind" command). It reports whether it sent any.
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
// in the chat, where the platform can.
func (svc *Service) sendRequestReminder(ctx context.Context, r *Request) {
	var id string
	var err error
	link := svc.payLink(r.ChatID, r.Payee.ID)
	if mn, ok := svc.msg.(Mentioner); ok && r.Payee.ID != "" {
		id, err = mn.SendMentions(ctx, r.ChatID, requestText(r, mn.MentionText(r.Payee), link), []string{r.Payee.ID}, true)
	} else if ok {
		id, err = mn.SendMentions(ctx, r.ChatID, requestText(r, payeeText(r), link), nil, true)
	} else {
		id, err = svc.msg.SendText(ctx, r.ChatID, requestText(r, payeeText(r), link))
	}
	if err != nil {
		svc.log.Error("send instapay reminder failed", "request", r.ID, "chat", r.ChatID, "impact", "reminder skipped until next_at", "next_at", r.NextAt, "err", err)
		return
	}
	r.Reminders = append(r.Reminders, id)
	svc.saveRequest(r)
	svc.log.Info("instapay reminder sent", "request", r.ID, "chat", r.ChatID, "reminder_msg", id, "count", len(r.Reminders), "next_at", r.NextAt)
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

// payeeText names the payee in plain text: @username, else their name.
func payeeText(r *Request) string {
	switch {
	case r.Payee.Username != "":
		return "@" + r.Payee.Username
	case r.Payee.Name != "":
		return r.Payee.Name
	}
	return "the person " + r.Sender + " mentioned" // only without a Mentioner
}
