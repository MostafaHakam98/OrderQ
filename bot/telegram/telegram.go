// Package telegram connects the bot to Telegram's Bot API over plain HTTP,
// using long polling (no public URL needed).
//
// Setup: in @BotFather turn privacy mode off (/setprivacy -> Disable) so the
// bot sees group messages, and make the bot a group admin so it receives
// reaction updates.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"orderbot/api"
)

// Client is a minimal Telegram Bot API client. It implements api.Chat.
type Client struct {
	token string
	base  string
	http  *http.Client
	log   *slog.Logger
	me    User
}

// New returns a client for the given bot token.
func New(token string, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{token: token, base: "https://api.telegram.org", http: &http.Client{Timeout: 70 * time.Second}, log: log}
}

// User is a Telegram user.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type message struct {
	MessageID       int64       `json:"message_id"`
	From            *User       `json:"from"`
	Chat            chat        `json:"chat"`
	Text            string      `json:"text"`
	Caption         string      `json:"caption"`
	ReplyTo         *message    `json:"reply_to_message"`
	Photo           []photoSize `json:"photo"`
	Document        *document   `json:"document"`
	Entities        []entity    `json:"entities"`
	CaptionEntities []entity    `json:"caption_entities"`
}

// entity is a formatted part of a message. A "text_mention" carries the user
// (people without a username); plain @username mentions are only in the text.
type entity struct {
	Type string `json:"type"`
	User *User  `json:"user"`
}

type photoSize struct {
	FileID string `json:"file_id"`
}

type document struct {
	FileID   string `json:"file_id"`
	MimeType string `json:"mime_type"`
}

type reactionType struct {
	Type  string `json:"type"`
	Emoji string `json:"emoji,omitempty"`
}

type reactionUpdate struct {
	Chat        chat           `json:"chat"`
	MessageID   int64          `json:"message_id"`
	User        *User          `json:"user"`
	OldReaction []reactionType `json:"old_reaction"`
	NewReaction []reactionType `json:"new_reaction"`
}

type update struct {
	UpdateID        int64           `json:"update_id"`
	Message         *message        `json:"message"`
	MessageReaction *reactionUpdate `json:"message_reaction"`
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/bot%s/%s", c.base, c.token, method), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), c.token, "<token>"))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var r apiResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("telegram %s: HTTP %d", method, resp.StatusCode)
	}
	if !r.OK {
		return fmt.Errorf("telegram %s: %s", method, r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// Connect checks the token and returns the bot's username (used to detect mentions).
func (c *Client) Connect(ctx context.Context) (string, error) {
	me, err := c.Me(ctx)
	return me.Username, err
}

// Me fetches the bot's own account (its username is used to detect mentions).
func (c *Client) Me(ctx context.Context) (User, error) {
	err := c.call(ctx, "getMe", struct{}{}, &c.me)
	return c.me, err
}

// SendText sends a plain-text message.
func (c *Client) SendText(ctx context.Context, chatID, text string) (string, error) {
	var m message
	err := c.call(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": text}, &m)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(m.MessageID, 10), nil
}

// EditText replaces the text of one of the bot's messages.
func (c *Client) EditText(ctx context.Context, chatID, msgID, text string) error {
	err := c.call(ctx, "editMessageText", map[string]any{"chat_id": chatID, "message_id": msgID, "text": text}, nil)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

// MentionText writes m as @username when they have one (that notifies them),
// else their name.
func (c *Client) MentionText(m api.Member) string {
	if m.Username != "" {
		return "@" + m.Username
	}
	return m.Name
}

// SendMentions sends text as it is: a bot can't mention everyone on Telegram,
// and @usernames in the text already notify.
func (c *Client) SendMentions(ctx context.Context, chatID, text string, _ []string, _ bool) (string, error) {
	return c.SendText(ctx, chatID, text)
}

// React sets the bot's reaction on a message.
func (c *Client) React(ctx context.Context, chatID, msgID, emoji string) error {
	return c.call(ctx, "setMessageReaction", map[string]any{"chat_id": chatID, "message_id": msgID,
		"reaction": []reactionType{{Type: "emoji", Emoji: emoji}}}, nil)
}

// FetchImage downloads a photo (up to 10 MB) by its file id.
func (c *Client) FetchImage(ctx context.Context, fileID string) ([]byte, string, error) {
	var f struct {
		FilePath string `json:"file_path"`
	}
	if err := c.call(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/file/bot%s/%s", c.base, c.token, f.FilePath), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", errors.New(strings.ReplaceAll(err.Error(), c.token, "<token>"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("telegram file download: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, "", err
	}
	return data, http.DetectContentType(data), nil
}

// Typing shows "typing…" in the chat for about 5 seconds.
func (c *Client) Typing(ctx context.Context, chatID string) error {
	return c.call(ctx, "sendChatAction", map[string]any{"chat_id": chatID, "action": "typing"}, nil)
}

// Run polls Telegram for updates until ctx is cancelled.
func (c *Client) Run(ctx context.Context, h api.Handler) {
	var offset int64
	for ctx.Err() == nil {
		var updates []update
		err := c.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 50,
			"allowed_updates": []string{"message", "message_reaction"}}, &updates)
		if err != nil {
			if ctx.Err() == nil {
				c.log.Error("telegram poll failed", "retry_in", 3*time.Second, "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(3 * time.Second):
				}
			}
			continue
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			c.dispatch(ctx, u, h)
		}
	}
}

func (c *Client) dispatch(ctx context.Context, u update, h api.Handler) {
	switch {
	case u.Message != nil && u.Message.From != nil && !u.Message.From.IsBot:
		m := u.Message
		text := m.Text
		if text == "" {
			text = m.Caption
		}
		out := api.Message{
			ChatID:      strconv.FormatInt(m.Chat.ID, 10),
			MsgID:       strconv.FormatInt(m.MessageID, 10),
			From:        member(m.From),
			Text:        text,
			Private:     m.Chat.Type == "private",
			MentionsBot: c.me.Username != "" && strings.Contains(strings.ToLower(text), "@"+strings.ToLower(c.me.Username)),
		}
		for _, e := range append(m.Entities, m.CaptionEntities...) {
			if e.Type == "text_mention" && e.User != nil && e.User.ID != c.me.ID {
				out.Mentions = append(out.Mentions, member(e.User))
			}
		}
		if n := len(m.Photo); n > 0 {
			out.ImageID = m.Photo[n-1].FileID // the largest size
		} else if m.Document != nil && strings.HasPrefix(m.Document.MimeType, "image/") {
			out.ImageID = m.Document.FileID
		}
		if m.ReplyTo != nil {
			out.ReplyToMsgID = strconv.FormatInt(m.ReplyTo.MessageID, 10)
			out.ReplyToBot = m.ReplyTo.From != nil && m.ReplyTo.From.ID == c.me.ID
		}
		h.HandleMessage(ctx, out)

	case u.MessageReaction != nil && u.MessageReaction.User != nil && !u.MessageReaction.User.IsBot:
		r := u.MessageReaction
		had, has := emojis(r.OldReaction), emojis(r.NewReaction)
		base := api.Reaction{ChatID: strconv.FormatInt(r.Chat.ID, 10), MsgID: strconv.FormatInt(r.MessageID, 10), From: member(r.User)}
		for e := range has {
			if !had[e] {
				base.Emoji, base.Added = e, true
				h.HandleReaction(ctx, base)
			}
		}
		for e := range had {
			if !has[e] {
				base.Emoji, base.Added = e, false
				h.HandleReaction(ctx, base)
			}
		}
	}
}

func emojis(rs []reactionType) map[string]bool {
	out := map[string]bool{}
	for _, r := range rs {
		if r.Type == "emoji" {
			out[r.Emoji] = true
		}
	}
	return out
}

func member(u *User) api.Member {
	return api.Member{ID: strconv.FormatInt(u.ID, 10), Name: strings.TrimSpace(u.FirstName + " " + u.LastName), Username: u.Username}
}
