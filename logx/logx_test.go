package logx

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestLine(t *testing.T) {
	var buf bytes.Buffer
	loc, _ := time.LoadLocation("Africa/Cairo")
	log := New(&buf, Options{Location: loc}).With("chat", "g1")
	log.Warn("not applied", "why", "Which restaurant?", "n", 3, "err", errors.New("boom"),
		slog.Group("req", "id", 7), "took", 1500*time.Millisecond)
	log.Debug("hidden")

	got := strings.TrimRight(buf.String(), "\n")
	if strings.Count(buf.String(), "\n") != 1 {
		t.Fatalf("want one line (debug hidden), got %q", buf.String())
	}
	_, rest, _ := strings.Cut(got, " WARN  ") // after the timestamp
	want := `not applied            chat=g1 why="Which restaurant?" n=3 err=boom req.id=7 took=1.5s`
	if rest != want {
		t.Errorf("got  %q\nwant %q", rest, want)
	}
}

func TestColorOnlyWhenAsked(t *testing.T) {
	var plain, color bytes.Buffer
	New(&plain, Options{}).Error("x", "err", "e")
	New(&color, Options{Color: true}).Error("x", "err", "e")
	if strings.Contains(plain.String(), "\x1b[") || !strings.Contains(color.String(), "\x1b[") {
		t.Errorf("plain %q, color %q", plain.String(), color.String())
	}
}
