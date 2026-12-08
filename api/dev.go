//go:build dev

package api

import (
	"context"
	"regexp"
	"strings"
)

// DevBuild says whether this binary has the testing commands
// (Config.DevImpersonate). Only the test build has them: go build -tags dev.
const DevBuild = true

var impersonation = regexp.MustCompile(`(?is)^\s*as\s+([^:\n]{1,40}):\s*(.*)$`)

// devAccount starts the account ids of people played with "as <name>:".
// They aren't real accounts, so nobody is mentioned for them.
const devAccount = "dev:"

func isDevAccount(id string) bool { return strings.HasPrefix(id, devAccount) }

// devCommand handles the testing commands of Config.DevImpersonate. "as ali:
// <text>" rewrites m as if Ali sent <text>; "as ali: paid" / "unpaid" act like
// Ali's 👍 on the chat's latest split; "remind" (or "as ali: remind") sends
// this chat's payment, Instapay and receipt reminders now, without changing
// when the next payment and Instapay ones go out. It reports whether m was fully handled.
func (svc *Service) devCommand(ctx context.Context, m *Message) bool {
	if p := impersonation.FindStringSubmatch(m.Text); p != nil {
		name := clean(p[1])
		m.From = Member{ID: devAccount + norm(name), Name: name}
		m.Text = p[2]
		svc.log.Info("dev: acting as someone else", "as", m.From.ID)
		if cmd := norm(m.Text); cmd == "paid" || cmd == "unpaid" {
			svc.remember(m.ChatID, m.From)
			if splits := svc.ordersIn(m.ChatID, isSplit); len(splits) > 0 {
				o := splits[len(splits)-1]
				svc.reaction(ctx, Reaction{ChatID: m.ChatID, MsgID: o.SplitMsgID, From: m.From, Emoji: ReactOK, Added: cmd == "paid"})
			}
			return true
		}
	}
	if norm(m.Text) == "remind" {
		svc.log.Info("dev: reminders requested")
		orders := svc.remindChat(ctx, m.ChatID)
		receipts := svc.ordersIn(m.ChatID, waitsForReceipt)
		for _, o := range receipts {
			svc.remindReceipt(ctx, o)
		}
		if !svc.remindRequestsNow(ctx, m.ChatID) && !orders && len(receipts) == 0 {
			svc.send(ctx, m.ChatID, "Nobody owes anything here, so there's no reminder to send.")
		}
		return true
	}
	return false
}
