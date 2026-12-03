// Command orderbot runs the group order bot on Telegram.
//
// Environment:
//
//	TELEGRAM_TOKEN  bot token from @BotFather (required)
//	GEMINI_API_KEY  Google AI Studio key (required)
//	GEMINI_MODEL    Gemini model (default gemini-flash-latest)
//	GEMINI_THINKING Gemini 3 thinking level: minimal (default), low, medium, high, or off
//	GEMINI_RETRIES  retries when Gemini is unavailable (default 2; 0 = off)
//	DB_PATH         SQLite file (default /data/orderbot.db)
//	DEFAULT_CUTOFF_MINUTES  orders opened without a cutoff close after this (default 30)
//	DEV_IMPERSONATE 1 = testing: "as ali: ..." acts as Ali (never in real groups)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata" // Africa/Cairo without OS time zone files

	"orderbot/bot"
	"orderbot/llm"
	"orderbot/store"
	"orderbot/telegram"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	token, key := os.Getenv("TELEGRAM_TOKEN"), os.Getenv("GEMINI_API_KEY")
	if token == "" || key == "" {
		log.Error("TELEGRAM_TOKEN and GEMINI_API_KEY must be set (see .env.example)")
		os.Exit(2)
	}
	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "/data/orderbot.db"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	tg := telegram.New(token, log)
	me, err := tg.Me(ctx)
	if err != nil {
		return err
	}
	gem := llm.New(key, os.Getenv("GEMINI_MODEL"), os.Getenv("GEMINI_THINKING"))
	gem.Log = log
	if v := os.Getenv("GEMINI_RETRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("GEMINI_RETRIES must be 0 or more, got %q", v)
		}
		gem.Retries = n
	}

	dev := os.Getenv("DEV_IMPERSONATE") == "1"
	cutoff := 30 * time.Minute
	if v := os.Getenv("DEFAULT_CUTOFF_MINUTES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("DEFAULT_CUTOFF_MINUTES must be a positive number of minutes, got %q", v)
		}
		cutoff = time.Duration(n) * time.Minute
	}
	b, err := bot.New(bot.Config{Messenger: tg, LLM: gem, Store: st, BotUsername: me.Username, Log: log,
		DevImpersonate: dev, DefaultCutoff: cutoff})
	if err != nil {
		return err
	}
	if dev {
		log.Warn("DEV_IMPERSONATE is on: 'as <name>: ...' messages act as other people. Turn it off for real groups.")
	}
	log.Info("started", "bot", "@"+me.Username, "model", gem.Model, "thinking", gem.Thinking, "retries", gem.Retries, "default_cutoff", cutoff, "db", dbPath)

	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				b.Tick(ctx)
			}
		}
	}()
	tg.Run(ctx, b)
	log.Info("stopped")
	return nil
}
