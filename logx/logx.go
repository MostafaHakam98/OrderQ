// Package logx prints slog records as one readable line each:
//
//	Dec 06 10:36:23 INFO  reminder sent          chat=1203…@g.us orders=3 unpaid=11
//	Dec 06 10:36:25 WARN  not applied            chat=… msg=3A70… why="Which restaurant?"
//
// Times are in the bot's time zone, messages are padded so the attributes
// line up, and levels are colored when color is on.
package logx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Options configures the handler.
type Options struct {
	Level    slog.Leveler   // default Info
	Color    bool           // ANSI colors
	Location *time.Location // default time.Local
}

// New returns a logger writing to w.
func New(w io.Writer, o Options) *slog.Logger {
	if o.Level == nil {
		o.Level = slog.LevelInfo
	}
	if o.Location == nil {
		o.Location = time.Local
	}
	return slog.New(&handler{mu: &sync.Mutex{}, w: w, o: o})
}

// FromEnv reads LOG_LEVEL (debug, info, warn, error; default info) and
// LOG_COLOR (1 or 0; default: on when stderr is a terminal) and returns a
// logger writing to stderr.
func FromEnv(loc *time.Location) (*slog.Logger, error) {
	var level slog.Level
	if v := os.Getenv("LOG_LEVEL"); v != "" {
		if err := level.UnmarshalText([]byte(v)); err != nil {
			return nil, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error, got %q", v)
		}
	}
	color := isTerminal(os.Stderr)
	switch os.Getenv("LOG_COLOR") {
	case "1", "true", "on":
		color = true
	case "0", "false", "off":
		color = false
	}
	return New(os.Stderr, Options{Level: level, Color: color, Location: loc}), nil
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

const msgWidth = 22 // messages are padded to this many characters

const (
	reset  = "\x1b[0m"
	dim    = "\x1b[2m"
	bold   = "\x1b[1m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	blue   = "\x1b[34m"
)

type handler struct {
	mu     *sync.Mutex
	w      io.Writer
	o      Options
	attrs  string // preformatted " k=v" pairs from With
	prefix string // group prefix for keys, e.g. "req."
}

func (h *handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.o.Level.Level() }

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	var sb strings.Builder
	for _, a := range as {
		h.writeAttr(&sb, h.prefix, a)
	}
	c := *h
	c.attrs += sb.String()
	return &c
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.prefix += name + "."
	return &c
}

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	var sb strings.Builder
	h.paint(&sb, dim, r.Time.In(h.o.Location).Format("Jan 02 15:04:05"))
	sb.WriteByte(' ')
	h.paint(&sb, levelColor(r.Level), fmt.Sprintf("%-5s", levelName(r.Level)))
	sb.WriteByte(' ')
	msg := r.Message
	if r.Level >= slog.LevelWarn {
		h.paint(&sb, bold, msg)
	} else {
		sb.WriteString(msg)
	}
	if r.NumAttrs() > 0 || h.attrs != "" {
		sb.WriteString(strings.Repeat(" ", max(1, msgWidth-utf8.RuneCountInString(msg)+1)))
	}
	sb.WriteString(strings.TrimPrefix(h.attrs, " "))
	first := h.attrs == ""
	r.Attrs(func(a slog.Attr) bool {
		var one strings.Builder
		h.writeAttr(&one, h.prefix, a)
		s := one.String()
		if first {
			s = strings.TrimPrefix(s, " ")
			first = false
		}
		sb.WriteString(s)
		return true
	})
	sb.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, sb.String())
	return err
}

func (h *handler) writeAttr(sb *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if a.Value.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, g := range a.Value.Group() {
			h.writeAttr(sb, p, g)
		}
		return
	}
	sb.WriteByte(' ')
	h.paint(sb, dim, prefix+a.Key+"=")
	v := h.value(a.Value)
	if a.Key == "err" {
		h.paint(sb, red, v)
	} else {
		sb.WriteString(v)
	}
}

func (h *handler) value(v slog.Value) string {
	var s string
	switch v.Kind() {
	case slog.KindTime:
		s = v.Time().In(h.o.Location).Format("Jan 02 15:04")
	case slog.KindDuration:
		s = v.Duration().String()
	default:
		s = v.String()
	}
	if s == "" || strings.ContainsAny(s, " =\"\n\t") {
		return strconv.Quote(s)
	}
	return s
}

func (h *handler) paint(sb *strings.Builder, color, s string) {
	if !h.o.Color {
		sb.WriteString(s)
		return
	}
	sb.WriteString(color)
	sb.WriteString(s)
	sb.WriteString(reset)
}

func levelName(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARN"
	case l >= slog.LevelInfo:
		return "INFO"
	}
	return "DEBUG"
}

func levelColor(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return red + bold
	case l >= slog.LevelWarn:
		return yellow + bold
	case l >= slog.LevelInfo:
		return green
	}
	return blue
}
