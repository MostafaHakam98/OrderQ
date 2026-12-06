package api

import (
	"fmt"
	"time"
)

// With Config.ReadAll the model reads every group message, so it can follow
// a conversation: "Had 3ayz costa?" -> "Mmken ana" -> "Latte medium full
// cream milk". It gets the messages before the one it reads, kept in memory
// only, with people as "sender" / "person N" so it never sees account names.

const (
	recentKeep = 12            // messages kept per chat
	recentAge  = 3 * time.Hour // older ones aren't context any more
)

type recentLine struct {
	from string // account id
	text string
	at   time.Time
}

// addRecent returns the chat's recent messages as the model sees them next to
// m, then adds m. Without ReadAll it keeps nothing.
func (svc *Service) addRecent(m Message) []ChatLine {
	if !svc.readAll || m.Text == "" {
		return nil
	}
	now := svc.now()
	var kept []recentLine
	for _, l := range svc.recent[m.ChatID] {
		if now.Sub(l.at) < recentAge {
			kept = append(kept, l)
		}
	}
	people := map[string]string{m.From.ID: "sender"}
	out := make([]ChatLine, 0, len(kept))
	for _, l := range kept {
		if _, ok := people[l.from]; !ok {
			people[l.from] = fmt.Sprintf("person %d", len(people))
		}
		out = append(out, ChatLine{From: people[l.from], Text: l.text})
	}
	kept = append(kept, recentLine{from: m.From.ID, text: m.Text, at: now})
	if len(kept) > recentKeep {
		kept = kept[len(kept)-recentKeep:]
	}
	svc.recent[m.ChatID] = kept
	return out
}
