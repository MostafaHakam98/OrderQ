package api

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
)

// atName names m as @username when known, else by name.
func atName(m Member) string {
	if m.Username != "" {
		return "@" + m.Username
	}
	return m.Name
}

// shareMention returns how a message in o's chat names a share's person: a
// mention when the share has an account (added to *ids once), else the name
// as written.
func (svc *Service) shareMention(o *Order, ids *[]string) func(*Share) string {
	return func(s *Share) string {
		if s.AccountID == "" || isDevAccount(s.AccountID) { // nobody to mention
			return atName(Member{Name: s.Name, Username: s.Username})
		}
		m, ok := svc.members[o.ChatID][s.AccountID]
		if !ok {
			m = Member{ID: s.AccountID, Name: s.Name, Username: s.Username}
		}
		if !slices.Contains(*ids, s.AccountID) {
			*ids = append(*ids, s.AccountID)
		}
		return svc.msg.MentionText(m)
	}
}

// member is account id as the bot knows them in a chat (only the id if it
// doesn't).
func (svc *Service) member(chatID, id string) Member {
	if m, ok := svc.members[chatID][id]; ok {
		return m
	}
	return Member{ID: id}
}

// initiator names who started o (and paid the restaurant).
func (svc *Service) initiator(o *Order) string {
	return atName(Member{Name: o.InitiatorName, Username: svc.member(o.ChatID, o.InitiatorID).Username})
}

// remember records a member of a chat, keeping a name or username already
// known when m doesn't carry one (a group roster often has no names).
func (svc *Service) remember(chatID string, m Member) {
	if svc.members[chatID] == nil {
		svc.members[chatID] = map[string]Member{}
	}
	old := svc.members[chatID][m.ID]
	if m.Name == "" {
		m.Name = old.Name
	}
	if m.Username == "" {
		m.Username = old.Username
	}
	svc.members[chatID][m.ID] = m
}

// rosterEvery is how often a group's member list is reloaded, to pick up
// people who joined.
const rosterEvery = time.Hour

// orient loads a group's members when the chat platform can list them: the
// first time the bot deals with the group, then at most every rosterEvery.
// Knowing everyone lets written names match people who never spoke, and lets
// reminders mention them.
func (svc *Service) orient(ctx context.Context, chatID string) {
	r, ok := svc.msg.(Roster)
	if !ok {
		return
	}
	if last, ok := svc.oriented[chatID]; ok && svc.now().Sub(last) < rosterEvery {
		return
	}
	svc.oriented[chatID] = svc.now()
	ms, err := r.Members(ctx, chatID)
	if err != nil {
		svc.log.Warn("couldn't list group members", "chat", chatID,
			"impact", "only people who spoke can be matched or mentioned", "err", err)
		return
	}
	named := 0
	for _, m := range ms {
		if m.ID == "" {
			continue
		}
		svc.remember(chatID, m)
		if m.Name != "" {
			named++
		}
	}
	svc.log.Info("group members loaded", "chat", chatID, "members", len(ms), "named", named)
}

// linkShares gives unpaid shares that have only a written name the account
// that name now matches (a stored link, or a member found since the split),
// so reminders can mention them and their 👍 counts.
func (svc *Service) linkShares(ctx context.Context, chatID string, orders []*Order) {
	resolve := svc.resolver(chatID)
	for _, o := range orders {
		for _, s := range o.Shares {
			if s.Paid || s.AccountID != "" {
				continue
			}
			if id := resolve(s.Name); id != "" {
				svc.claim(ctx, o, s, svc.member(chatID, id))
			}
		}
	}
}

// learnOwnNames stores, as the sender's, names they wrote in an order that
// are one of their own names: Islam Ahmed writing "latte (islam)" or
// "latte (ahmed)" means them, from now on. This is the only place a part
// of a name counts: written names are otherwise matched to members only by
// full name, first name or username (see nameMatches), so people with similar
// names don't compete. A name already linked, or that fits another member,
// is left alone.
func (svc *Service) learnOwnNames(m Message, written []NameQty) {
	if len(written) == 0 {
		return
	}
	links := svc.nameLinks(m.ChatID)
	for _, n := range written {
		k := norm(n.Name)
		if k == "" || links[k] != "" || !ownName(k, m.From) {
			continue
		}
		if svc.fitsOther(m.ChatID, k, m.From.ID) {
			continue
		}
		if err := svc.st.LinkName(m.ChatID, k, m.From.ID); err != nil {
			svc.log.Error("store: link name failed", "impact", "own name not remembered", "err", err)
			return
		}
		links[k] = m.From.ID
		svc.log.Info("own name learned", "chat", m.ChatID, "from", m.From.ID)
	}
}

// ownName says whether n (normalized) is the sender's username, full name,
// or one word of it.
func ownName(n string, m Member) bool {
	return nameMatches(n, m) || slices.Contains(strings.Fields(norm(m.Name)), n)
}

// fitsOther says whether a known member other than id matches name n.
func (svc *Service) fitsOther(chatID, n, id string) bool {
	for _, o := range svc.members[chatID] {
		if o.ID != id && nameMatches(n, o) {
			return true
		}
	}
	return false
}

// listNames is every name written in a list.
func listNames(lines []ItemLine) []NameQty {
	var out []NameQty
	for _, l := range lines {
		out = append(out, l.Names...)
	}
	return out
}

// resolver matches written names to accounts: stored "I'm X" links first,
// then the username / display name / first name of members the bot knows
// (from their messages, or the group's member list).
func (svc *Service) resolver(chatID string) resolver {
	links := svc.nameLinks(chatID)
	members := svc.members[chatID]
	return func(name string) string {
		n := norm(name)
		if id, ok := links[n]; ok {
			return id
		}
		found := ""
		for _, m := range members {
			if nameMatches(n, m) {
				if found != "" && found != m.ID {
					return ""
				}
				found = m.ID
			}
		}
		return found
	}
}

// nameLinks is the chat's stored name -> account links (see LinkName). On a
// store error it logs and returns none.
func (svc *Service) nameLinks(chatID string) map[string]string {
	links, err := svc.st.NameLinks(chatID)
	if err != nil {
		svc.log.Error("store: load name links failed", "chat", chatID, "impact", "\"I'm X\" and learned names not matched", "err", err)
		return map[string]string{}
	}
	return links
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

// A mention, not the "@" inside an address like mennawaleedd@instapay.
var atUsernameRe = regexp.MustCompile(`(?:^|[^\w.@])@([A-Za-z0-9_]{3,32})`)

// nameMatches says whether written name n (normalized) can mean member m.
func nameMatches(n string, m Member) bool {
	if n == "" {
		return false
	}
	if m.Username != "" && n == norm(m.Username) {
		return true
	}
	full := norm(m.Name)
	if n == full {
		return true
	}
	f := strings.Fields(full)
	return len(f) > 0 && n == f[0]
}
