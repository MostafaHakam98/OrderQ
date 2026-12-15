// Command replay runs an exported WhatsApp chat through the bot, with the
// configured model (Gemini by default), and prints what the bot would have
// done: each message, then the bot's reactions, messages and edits.
//
//	replay <chat.md>
//
// The chat is WhatsApp's "[dd/mm/yyyy, hh:mm:ss] Name: text" lines, with
// photos as "![...](Attachments/x.jpeg)" lines (sent by the message above
// them). The clock follows the messages, so cutoffs and reminders fire as
// they would have. Everyone who writes is a group member from the start.
// LLM_READS_ALL=1 replays in that mode (with MODEL_PROVIDER=openai only).
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"orderbot/api"
	"orderbot/logx"
	"orderbot/model"
	"orderbot/store"
)

var (
	headerRe = regexp.MustCompile(`^\[(\d{2}/\d{2}/\d{4}, \d{2}:\d{2}:\d{2})\] (?:~\s*)?([^:]+): ?(.*)$`)
	photoRe  = regexp.MustCompile(`^!\[[^\]]*\]\(([^)]+)\)$`)
	editedRe = regexp.MustCompile(`\s*\x{200e}?<This message was edited>`)
)

type message struct {
	at    time.Time
	from  string
	text  string
	photo string // path, for a photo message
}

func parse(path string, loc *time.Location) ([]message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []message
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " ")
		trimmed := strings.TrimSpace(line)
		if h := headerRe.FindStringSubmatch(trimmed); h != nil {
			at, err := time.ParseInLocation("02/01/2006, 15:04:05", h[1], loc)
			if err != nil {
				return nil, err
			}
			out = append(out, message{at: at, from: strings.TrimSpace(h[2]), text: h[3]})
			continue
		}
		if len(out) == 0 {
			continue // the title
		}
		last := &out[len(out)-1]
		if p := photoRe.FindStringSubmatch(trimmed); p != nil {
			out = append(out, message{at: last.at, from: last.from, photo: filepath.Join(filepath.Dir(path), p[1])})
			continue
		}
		if last.photo != "" {
			if trimmed != "" {
				return nil, fmt.Errorf("text after a photo: %q", trimmed)
			}
			continue
		}
		last.text += "\n" + line
	}
	for i := range out {
		out[i].text = strings.TrimSpace(editedRe.ReplaceAllString(out[i].text, ""))
	}
	return out, sc.Err()
}

// chat is a WhatsApp-like group that prints what the bot does.
type chat struct {
	w       io.Writer
	members []api.Member
	n       int
	photos  map[string]string // image id -> file
}

func (c *chat) out(format string, a ...any) { fmt.Fprintf(c.w, "    BOT "+format+"\n", a...) }

func (c *chat) SendText(_ context.Context, _, text string) (string, error) {
	c.n++
	c.out("says [bot%d]:\n%s", c.n, indent(text))
	return fmt.Sprintf("bot%d", c.n), nil
}

func (c *chat) SendMentions(ctx context.Context, chatID, text string, _ []string, _ bool) (string, error) {
	return c.SendText(ctx, chatID, text)
}

func (c *chat) EditText(_ context.Context, _, id, text string) error {
	c.out("edits %s:\n%s", id, indent(text))
	return nil
}

func (c *chat) EditMentions(ctx context.Context, chatID, id, text string, _ []string) error {
	return c.EditText(ctx, chatID, id, text)
}

func (c *chat) React(_ context.Context, _, id, emoji string) error {
	c.out("reacts %s to %s", emoji, id)
	return nil
}

func (c *chat) Typing(context.Context, string) error { return nil }

func (c *chat) FetchImage(_ context.Context, id string) ([]byte, string, error) {
	data, err := os.ReadFile(c.photos[id])
	return data, "image/jpeg", err
}

func (c *chat) MentionText(m api.Member) string { return "@" + m.Name }

func (c *chat) Members(context.Context, string) ([]api.Member, error) { return c.members, nil }

func indent(s string) string { return "        | " + strings.ReplaceAll(s, "\n", "\n        | ") }

// paced keeps model calls under the free tier's rate limit.
type paced struct {
	api.Model
	mu   sync.Mutex
	last time.Time
	gap  time.Duration
}

func (p *paced) wait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := p.gap - time.Since(p.last); d > 0 {
		time.Sleep(d)
	}
	p.last = time.Now()
}

func (p *paced) Interpret(ctx context.Context, c api.Context) (api.Interpretation, error) {
	p.wait()
	return p.Model.Interpret(ctx, c)
}

func (p *paced) ReadReceipt(ctx context.Context, c api.ReceiptContext, image []byte, mime string) (api.Receipt, error) {
	p.wait()
	return p.Model.ReadReceipt(ctx, c, image, mime)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: replay <chat.md>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path string) error {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		return err
	}
	msgs, err := parse(path, loc)
	if err != nil {
		return err
	}
	w := os.Stdout
	log := logx.New(w, logx.Options{Location: loc})
	m, err := model.FromEnv(log)
	if err != nil {
		return err
	}
	st, err := store.Open(":memory:")
	if err != nil {
		return err
	}
	defer st.Close()

	c := &chat{w: w, photos: map[string]string{}}
	ids := map[string]string{}
	for _, msg := range msgs {
		if _, ok := ids[msg.from]; !ok {
			ids[msg.from] = fmt.Sprintf("2010%07d@s.whatsapp.net", len(ids)+1)
			c.members = append(c.members, api.Member{ID: ids[msg.from], Name: msg.from})
		}
	}
	readAll := os.Getenv("LLM_READS_ALL") == "1"
	if readAll && m.Provider != "openai" {
		return fmt.Errorf("LLM_READS_ALL needs MODEL_PROVIDER=openai: every message would go to %s", m.Provider)
	}
	gap := 5 * time.Second // Gemini's free tier
	if m.Provider == "openai" {
		gap = 0
	}
	now := msgs[0].at.Add(-time.Minute)
	svc, err := api.New(api.Config{Chat: c, Model: &paced{Model: m.Model, gap: gap}, Store: st,
		BotUsername: api.Name, Location: loc, Now: func() time.Time { return now }, Log: log,
		ReadAll: readAll, DefaultCutoff: 30 * time.Minute})
	if err != nil {
		return err
	}
	ctx := context.Background()
	for i, msg := range msgs {
		for now.Before(msg.at) { // the bot ticks every 15s; once a minute is enough here
			now = now.Add(time.Minute)
			if now.After(msg.at) {
				now = msg.at
			}
			svc.Tick(ctx)
		}
		id := fmt.Sprintf("m%d", i+1)
		in := api.Message{ChatID: "group@g.us", MsgID: id, From: api.Member{ID: ids[msg.from], Name: msg.from}, Text: msg.text}
		if msg.photo != "" {
			in.ImageID = id
			c.photos[id] = msg.photo
			fmt.Fprintf(w, "\n[%s] %s %s: <photo %s>\n", msg.at.Format("02/01 15:04"), id, msg.from, filepath.Base(msg.photo))
		} else {
			fmt.Fprintf(w, "\n[%s] %s %s:\n%s\n", msg.at.Format("02/01 15:04"), id, msg.from, indent(msg.text))
		}
		svc.HandleMessage(ctx, in)
	}
	end := msgs[len(msgs)-1].at.Add(24 * time.Hour) // a day after: reminders
	fmt.Fprintf(w, "\n--- the day after the last message ---\n")
	for now.Before(end) {
		now = now.Add(time.Minute)
		svc.Tick(ctx)
	}
	return nil
}
