// Package whatsapp connects the bot to WhatsApp as a linked device (like
// WhatsApp Web), using whatsmeow. It is an unofficial client: use a spare
// number, not your personal one.
//
// First start: set WHATSAPP_PHONE (international format, digits only, e.g.
// 201001234567). The bot logs an 8-character pairing code; on the phone open
// WhatsApp → Linked devices → Link a device → Link with phone number instead,
// and enter it. The session is then kept in WHATSAPP_DB.
package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"orderbot/api"
)

// name is how the bot refers to itself in text sent to the api, so a
// mention like "@201001234567" reads as "@Qcrumb".
const name = api.Name

const memory = 5000 // how many recent messages to remember (for reactions and photos)

// Client is a WhatsApp linked device. It implements api.Chat.
type Client struct {
	cli    *whatsmeow.Client
	phone  string
	log    *slog.Logger
	events chan any

	mu       sync.Mutex
	typing   map[string]*time.Timer         // chat -> pending "stopped typing"
	pauseIn  time.Duration                  // how long "typing…" lasts without a refresh
	senders  map[string]types.JID           // chat/msg -> sender, to react to a message
	images   map[string]*waE2E.ImageMessage // image id -> photo, downloaded only if needed
	reaction map[string]string              // chat/msg/user -> that user's current reaction
}

// New opens the session store. phone is only needed for the first link.
func New(dbPath, phone string, log *slog.Logger) (*Client, error) {
	if log == nil {
		log = slog.Default()
	}
	container, err := sqlstore.New(context.Background(), "sqlite",
		"file:"+dbPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", waLogger{log, "whatsapp-db"})
	if err != nil {
		return nil, fmt.Errorf("whatsapp session store: %w", err)
	}
	device, err := container.GetFirstDevice(context.Background())
	if err != nil {
		return nil, err
	}
	c := &Client{
		cli:      whatsmeow.NewClient(device, waLogger{log, "whatsapp"}),
		phone:    strings.TrimPrefix(strings.TrimSpace(phone), "+"),
		log:      log,
		events:   make(chan any, 256),
		typing:   map[string]*time.Timer{},
		pauseIn:  5 * time.Second,
		senders:  map[string]types.JID{},
		images:   map[string]*waE2E.ImageMessage{},
		reaction: map[string]string{},
	}
	c.cli.AddEventHandler(func(evt any) {
		switch e := evt.(type) {
		case *events.Message:
			c.events <- e // handled one at a time by Run, off whatsmeow's event loop
		case *events.Connected:
			c.log.Info("whatsapp connected")
		case *events.Disconnected:
			c.log.Warn("whatsapp disconnected", "note", "reconnecting")
		case *events.KeepAliveRestored:
			c.log.Info("whatsapp keepalive ok")
		case *events.LoggedOut:
			c.log.Error("whatsapp logged out", "reason", e.Reason.String(), "fix", "delete WHATSAPP_DB and link again")
		case *events.StreamReplaced:
			c.log.Error("whatsapp session replaced", "note", "the same session connected from somewhere else")
		}
	})
	return c, nil
}

// Connect logs in (linking with a pairing code the first time) and returns
// the name used for mentions.
func (c *Client) Connect(ctx context.Context) (string, error) {
	if c.cli.Store.ID != nil {
		return name, c.cli.Connect()
	}
	if c.phone == "" {
		return "", errors.New("this WhatsApp session isn't linked yet: set WHATSAPP_PHONE to the bot's number (digits only, e.g. 201001234567)")
	}
	qr, err := c.cli.GetQRChannel(ctx)
	if err != nil {
		return "", err
	}
	if err := c.cli.Connect(); err != nil {
		return "", err
	}
	<-qr // the connection is ready for pairing
	code, err := c.cli.PairPhone(ctx, c.phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		return "", fmt.Errorf("pairing: %w", err)
	}
	c.log.Warn("LINK WHATSAPP: on the bot's phone open WhatsApp → Linked devices → Link a device → Link with phone number instead, and enter this code",
		"code", code)
	for item := range qr {
		switch item.Event {
		case "success":
			c.log.Info("whatsapp linked")
			return name, nil
		case "code":
			continue
		default:
			return "", fmt.Errorf("linking failed: %s %v", item.Event, item.Error)
		}
	}
	return "", errors.New("linking timed out: restart to get a new code")
}

// Run delivers incoming messages and reactions to h until ctx is cancelled.
func (c *Client) Run(ctx context.Context, h api.Handler) {
	defer c.cli.Disconnect()
	for {
		select {
		case <-ctx.Done():
			return
		case evt := <-c.events:
			if m, ok := evt.(*events.Message); ok {
				c.dispatch(ctx, m, h)
			}
		}
	}
}

func (c *Client) self() []string {
	var users []string
	if c.cli.Store.ID != nil {
		users = append(users, c.cli.Store.ID.User)
	}
	if !c.cli.Store.LID.IsEmpty() {
		users = append(users, c.cli.Store.LID.User)
	}
	return users
}

func (c *Client) dispatch(ctx context.Context, e *events.Message, h api.Handler) {
	if e.Info.IsFromMe || !e.Info.IsGroup && !isPerson(e.Info.Chat) {
		return // status updates, channels, broadcast lists
	}
	in, reactions := c.convert(e)
	for _, r := range reactions {
		h.HandleReaction(ctx, r)
	}
	if in != nil {
		if in.Private {
			in.FromAlt = c.altID(ctx, e.Info.Sender, e.Info.SenderAlt)
		}
		h.HandleMessage(ctx, *in)
	}
}

// altID is the sender's other account id: their LID for a phone number, or
// the reverse, from the message or else this device's store; "" if unknown.
func (c *Client) altID(ctx context.Context, sender, alt types.JID) string {
	if !alt.IsEmpty() {
		return alt.ToNonAD().String()
	}
	var other types.JID
	var err error
	switch sender.Server {
	case types.DefaultUserServer:
		other, err = c.cli.Store.LIDs.GetLIDForPN(ctx, sender.ToNonAD())
	case types.HiddenUserServer:
		other, err = c.cli.Store.LIDs.GetPNForLID(ctx, sender.ToNonAD())
	}
	if err != nil || other.IsEmpty() {
		return ""
	}
	return other.ToNonAD().String()
}

// isPerson says whether chat is a one-to-one chat with someone.
func isPerson(chat types.JID) bool {
	return chat.Server == types.DefaultUserServer || chat.Server == types.HiddenUserServer
}

// convert turns a WhatsApp message into an api message, or into reaction
// changes (WhatsApp sends the new reaction; "" means it was removed).
func (c *Client) convert(e *events.Message) (*api.Message, []api.Reaction) {
	chat := e.Info.Chat.String()
	from := api.Member{ID: e.Info.Sender.ToNonAD().String(), Name: e.Info.PushName}
	msg := e.Message
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.senders) > memory {
		clear(c.senders)
		clear(c.images)
		clear(c.reaction)
	}

	if r := msg.GetReactionMessage(); r != nil {
		target := r.GetKey().GetID()
		key := chat + "/" + target + "/" + from.ID
		old, now := c.reaction[key], r.GetText()
		c.reaction[key] = now
		var out []api.Reaction
		if old != "" && old != now {
			out = append(out, api.Reaction{ChatID: chat, MsgID: target, From: from, Emoji: old, Added: false})
		}
		if now != "" && now != old {
			out = append(out, api.Reaction{ChatID: chat, MsgID: target, From: from, Emoji: now, Added: true})
		}
		return nil, out
	}

	out := &api.Message{ChatID: chat, MsgID: e.Info.ID, From: from, Private: !e.Info.IsGroup}
	var info *waE2E.ContextInfo
	switch {
	case msg.GetConversation() != "":
		out.Text = msg.GetConversation()
	case msg.GetExtendedTextMessage() != nil:
		out.Text = msg.GetExtendedTextMessage().GetText()
		info = msg.GetExtendedTextMessage().GetContextInfo()
	case msg.GetImageMessage() != nil:
		img := msg.GetImageMessage()
		out.Text, info, out.ImageID = img.GetCaption(), img.GetContextInfo(), e.Info.ID
		c.images[e.Info.ID] = img
	default:
		return nil, nil // stickers, audio, polls...
	}
	c.senders[chat+"/"+e.Info.ID] = e.Info.Sender

	self := c.self()
	isSelf := func(jid string) bool {
		j, err := types.ParseJID(jid)
		if err != nil {
			return false
		}
		for _, u := range self {
			if j.User == u {
				return true
			}
		}
		return false
	}
	if info != nil {
		out.ReplyToMsgID = info.GetStanzaID()
		out.ReplyToBot = info.GetParticipant() != "" && isSelf(info.GetParticipant())
		for _, j := range info.GetMentionedJID() {
			if isSelf(j) {
				out.MentionsBot = true
			} else if jid, err := types.ParseJID(j); err == nil {
				out.Mentions = append(out.Mentions, api.Member{ID: jid.ToNonAD().String()})
			}
		}
	}
	for _, u := range self { // "@201001234567" -> "@Qcrumb" for the LLM
		out.Text = strings.ReplaceAll(out.Text, "@"+u, "@"+name)
	}
	return out, nil
}

func (c *Client) SendText(ctx context.Context, chatID, text string) (string, error) {
	c.stopTyping(chatID)
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return "", err
	}
	resp, err := c.cli.SendMessage(ctx, jid, &waE2E.Message{Conversation: proto.String(text)})
	return resp.ID, err
}

// MentionText writes m as WhatsApp expects in text: "@" and the number (or
// LID) of their account, which the app shows as their name.
func (c *Client) MentionText(m api.Member) string {
	if j, err := types.ParseJID(m.ID); err == nil && j.User != "" {
		return "@" + j.User
	}
	return m.Name
}

// SendMentions sends text that mentions ids and, if all is set, every group
// member: "@all" in the text is marked as WhatsApp's mention of everyone (so
// the app highlights it), and the members are in the mention list too, so
// apps without that feature still notify them.
func (c *Client) SendMentions(ctx context.Context, chatID, text string, ids []string, all bool) (string, error) {
	c.stopTyping(chatID)
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return "", err
	}
	if all && jid.Server == types.GroupServer {
		info, err := c.cli.GetGroupInfo(ctx, jid)
		if err != nil {
			c.log.Error("couldn't list group members for @all", "chat", chatID, "err", err) // still send, mentioning ids only
		} else {
			for _, p := range info.Participants {
				ids = append(ids, p.JID.ToNonAD().String())
			}
		}
	}
	resp, err := c.cli.SendMessage(ctx, jid, mentionMessage(text, ids, c.self(), all && jid.Server == types.GroupServer))
	return resp.ID, err
}

// Members lists a group's members (never the bot) with the names WhatsApp
// has for them: their profile (push) name, else a saved contact name. Names
// are empty for people this device hasn't seen yet; mentions still work.
func (c *Client) Members(ctx context.Context, chatID string) ([]api.Member, error) {
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return nil, err
	}
	if jid.Server != types.GroupServer {
		return nil, nil
	}
	info, err := c.cli.GetGroupInfo(ctx, jid)
	if err != nil {
		return nil, err
	}
	self := c.self()
	var out []api.Member
	for _, p := range info.Participants {
		id := p.JID.ToNonAD()
		if id.User == "" || slices.Contains(self, id.User) {
			continue
		}
		out = append(out, api.Member{ID: id.String(), Name: c.contactName(ctx, p)})
	}
	return out, nil
}

// Phone is the phone number of an account, digits only with the country
// code, or "" when WhatsApp hides it: the account is a LID whose number this
// device hasn't learned.
func (c *Client) Phone(ctx context.Context, accountID string) (string, error) {
	j, err := types.ParseJID(accountID)
	if err != nil {
		return "", err
	}
	switch j.Server {
	case types.DefaultUserServer:
		return j.User, nil
	case types.HiddenUserServer:
		pn, err := c.cli.Store.LIDs.GetPNForLID(ctx, j.ToNonAD())
		if err != nil {
			return "", err
		}
		return pn.User, nil
	}
	return "", nil
}

// contactName is the best name the session store has for a participant,
// looked up by each of their ids (a group may use LIDs or phone numbers).
func (c *Client) contactName(ctx context.Context, p types.GroupParticipant) string {
	for _, j := range []types.JID{p.JID, p.PhoneNumber, p.LID} {
		if j.IsEmpty() {
			continue
		}
		ci, err := c.cli.Store.Contacts.GetContact(ctx, j.ToNonAD())
		if err != nil || !ci.Found {
			continue
		}
		for _, n := range []string{ci.PushName, ci.FullName, ci.FirstName, ci.BusinessName} {
			if n = strings.TrimSpace(n); n != "" {
				return n
			}
		}
	}
	return strings.TrimSpace(p.DisplayName)
}

// mentionMessage is a text message mentioning ids (once each, never the bot)
// and, if all is set, everyone ("@all").
func mentionMessage(text string, ids []string, self []string, all bool) *waE2E.Message {
	var mentioned []string
	seen := map[string]bool{}
	for _, id := range ids {
		j, err := types.ParseJID(id)
		if err != nil || seen[id] || slices.Contains(self, j.User) {
			continue
		}
		seen[id] = true
		mentioned = append(mentioned, id)
	}
	ci := &waE2E.ContextInfo{MentionedJID: mentioned}
	if all {
		ci.NonJIDMentions = proto.Uint32(1)
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String(text),
		ContextInfo: ci,
	}}
}

func (c *Client) EditText(ctx context.Context, chatID, msgID, text string) error {
	c.stopTyping(chatID)
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	_, err = c.cli.SendMessage(ctx, jid, c.cli.BuildEdit(jid, msgID, &waE2E.Message{Conversation: proto.String(text)}))
	return err
}

func (c *Client) EditMentions(ctx context.Context, chatID, msgID, text string, ids []string) error {
	c.stopTyping(chatID)
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	_, err = c.cli.SendMessage(ctx, jid, c.cli.BuildEdit(jid, msgID, mentionMessage(text, ids, c.self(), false)))
	return err
}

// React reacts to a message the bot has seen.
func (c *Client) React(ctx context.Context, chatID, msgID, emoji string) error {
	c.stopTyping(chatID)
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	sender, ok := c.senders[chatID+"/"+msgID]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown message %s", msgID)
	}
	_, err = c.cli.SendMessage(ctx, jid, c.cli.BuildReaction(jid, sender, msgID, emoji))
	return err
}

// Typing shows "typing…" in the chat. WhatsApp keeps showing it until told
// otherwise, so, like Telegram, it stops by itself if not refreshed within a
// few seconds, and right away when the bot sends something.
func (c *Client) Typing(ctx context.Context, chatID string) error {
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if t, ok := c.typing[chatID]; ok {
		t.Stop()
	}
	c.typing[chatID] = time.AfterFunc(c.pauseIn, func() { c.stopTyping(chatID) })
	c.mu.Unlock()
	return c.cli.SendChatPresence(ctx, jid, types.ChatPresenceComposing, types.ChatPresenceMediaText)
}

// stopTyping clears "typing…" if it is showing in the chat.
func (c *Client) stopTyping(chatID string) {
	c.mu.Lock()
	t, ok := c.typing[chatID]
	delete(c.typing, chatID)
	c.mu.Unlock()
	if !ok {
		return
	}
	t.Stop()
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.cli.SendChatPresence(ctx, jid, types.ChatPresencePaused, types.ChatPresenceMediaText); err != nil {
		c.log.Warn("couldn't stop typing", "chat", chatID, "err", err)
	}
}

// FetchImage downloads a photo the bot has seen.
func (c *Client) FetchImage(ctx context.Context, imageID string) ([]byte, string, error) {
	c.mu.Lock()
	img, ok := c.images[imageID]
	c.mu.Unlock()
	if !ok {
		return nil, "", fmt.Errorf("unknown image %s", imageID)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	data, err := c.cli.Download(ctx, img)
	return data, img.GetMimetype(), err
}

// waLogger sends whatsmeow's own logs to slog, so every line has one format.
// Its info logs are debug here, and its debug logs (every frame) are dropped.
type waLogger struct {
	log    *slog.Logger
	module string
}

func (l waLogger) Errorf(f string, a ...any) { l.log.Error(fmt.Sprintf(f, a...), "src", l.module) }
func (l waLogger) Warnf(f string, a ...any)  { l.log.Warn(fmt.Sprintf(f, a...), "src", l.module) }
func (l waLogger) Infof(f string, a ...any)  { l.log.Debug(fmt.Sprintf(f, a...), "src", l.module) }
func (l waLogger) Debugf(string, ...any)     {}
func (l waLogger) Sub(m string) waLog.Logger { return waLogger{l.log, l.module + "/" + m} }
