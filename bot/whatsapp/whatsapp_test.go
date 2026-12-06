package whatsapp

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"orderbot/api"
)

func newTestClient(t *testing.T) *Client {
	t.Helper()
	c, err := New(filepath.Join(t.TempDir(), "wa.db"), "", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	bot := types.NewJID("201000000000", types.DefaultUserServer)
	c.cli.Store.ID = &bot
	c.cli.Store.LID = types.NewJID("99999", types.HiddenUserServer)
	return c
}

func event(id string, msg *waE2E.Message) *events.Message {
	group := types.NewJID("12345", types.GroupServer)
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: group, Sender: types.NewJID("201111111111", types.DefaultUserServer), IsGroup: true},
			ID:            id,
			PushName:      "Marven Fawzy",
		},
		Message: msg,
	}
}

func TestConvertMessages(t *testing.T) {
	c := newTestClient(t)

	// Plain text.
	m, _ := c.convert(event("A1", &waE2E.Message{Conversation: proto.String("Lamada order:\n- 1x pepsi")}))
	if m == nil || m.ChatID != "12345@g.us" || m.MsgID != "A1" || m.From.Name != "Marven Fawzy" || m.Private || m.Text != "Lamada order:\n- 1x pepsi" {
		t.Fatalf("text: %+v", m)
	}

	// A mention of the bot (by its LID) that also replies to the bot.
	m, _ = c.convert(event("A2", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("@99999 order from Lamada"),
		ContextInfo: &waE2E.ContextInfo{
			MentionedJID: []string{"99999@lid"},
			StanzaID:     proto.String("B7"),
			Participant:  proto.String("201000000000@s.whatsapp.net"),
		},
	}}))
	if !m.MentionsBot || !m.ReplyToBot || m.ReplyToMsgID != "B7" || m.Text != "@OrderQ order from Lamada" {
		t.Fatalf("mention: %+v", m)
	}

	// Someone else mentioned: passed on by account id, the bot left out.
	m, _ = c.convert(event("A5", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String("Instapay @201222222222 @99999"),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{"201222222222@s.whatsapp.net", "99999@lid"}},
	}}))
	if len(m.Mentions) != 1 || m.Mentions[0].ID != "201222222222@s.whatsapp.net" || !m.MentionsBot {
		t.Fatalf("mentions: %+v", m)
	}

	// A photo with a caption.
	m, _ = c.convert(event("A3", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("receipt"), Mimetype: proto.String("image/jpeg")}}))
	if m.ImageID != "A3" || m.Text != "receipt" || c.images["A3"] == nil {
		t.Fatalf("image: %+v", m)
	}

	// Stickers and other types are ignored.
	if m, r := c.convert(event("A4", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{}})); m != nil || r != nil {
		t.Fatal("sticker converted")
	}
}

func TestConvertReactions(t *testing.T) {
	c := newTestClient(t)
	react := func(emoji string) *events.Message {
		return event("R", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key: &waCommon.MessageKey{ID: proto.String("SPLIT")}, Text: proto.String(emoji)}})
	}
	if _, r := c.convert(react("👍")); len(r) != 1 || r[0].Emoji != "👍" || !r[0].Added || r[0].MsgID != "SPLIT" {
		t.Fatalf("add: %+v", r)
	}
	// Changing 👍 to 🔥 removes 👍 and adds 🔥.
	if _, r := c.convert(react("🔥")); len(r) != 2 || r[0].Emoji != "👍" || r[0].Added || r[1].Emoji != "🔥" || !r[1].Added {
		t.Fatalf("change: %+v", r)
	}
	// Empty text: the reaction was removed.
	if _, r := c.convert(react("")); len(r) != 1 || r[0].Emoji != "🔥" || r[0].Added {
		t.Fatalf("remove: %+v", r)
	}
}

func TestTypingStops(t *testing.T) {
	c := newTestClient(t)
	c.pauseIn = 20 * time.Millisecond
	chat := "12345@g.us"
	pending := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.typing[chat]
		return ok
	}

	// Not connected, so sending fails, but the stop is still scheduled.
	c.Typing(context.Background(), chat)
	if !pending() {
		t.Fatal("no stop scheduled")
	}
	time.Sleep(60 * time.Millisecond)
	if pending() {
		t.Fatal("typing didn't stop by itself")
	}

	// Sending a message stops it right away.
	c.pauseIn = time.Hour
	c.Typing(context.Background(), chat)
	c.React(context.Background(), chat, "unknown", "👍")
	if pending() {
		t.Fatal("typing still on after the bot reacted")
	}
}

func TestMentions(t *testing.T) {
	c := newTestClient(t)
	if got := c.MentionText(api.Member{ID: "201222222222@s.whatsapp.net", Name: "Youssef"}); got != "@201222222222" {
		t.Fatalf("mention text %q", got)
	}
	if got := c.MentionText(api.Member{Name: "Youssef"}); got != "Youssef" {
		t.Fatalf("no account: %q", got)
	}
	// Payee plus every member (@all): each once, never the bot itself.
	m := mentionMessage("@all Instapay reminder: to @201222222222.", []string{
		"201222222222@s.whatsapp.net", "201111111111@s.whatsapp.net", "201222222222@s.whatsapp.net",
		"201000000000@s.whatsapp.net", "99999@lid", "55555@lid",
	}, c.self(), true)
	got := m.GetExtendedTextMessage().GetContextInfo().GetMentionedJID()
	want := []string{"201222222222@s.whatsapp.net", "201111111111@s.whatsapp.net", "55555@lid"}
	if m.GetExtendedTextMessage().GetText() != "@all Instapay reminder: to @201222222222." || !slices.Equal(got, want) {
		t.Fatalf("mentions %v, want %v", got, want)
	}
	if m.GetExtendedTextMessage().GetContextInfo().GetNonJIDMentions() != 1 {
		t.Fatal("@all not marked as a mention of everyone")
	}
	if mentionMessage("hi @201222222222", []string{"201222222222@s.whatsapp.net"}, c.self(), false).
		GetExtendedTextMessage().GetContextInfo().NonJIDMentions != nil {
		t.Fatal("marked @all without all")
	}
}
