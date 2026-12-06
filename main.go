// Command orderbot runs the group order bot: one binary, one container.
//
//	bot (Telegram or WhatsApp)  ->  api (order logic)  ->  model (Gemini)
//	                                    |
//	                                  store (SQLite)
//
// Environment:
//
//	PLATFORM                telegram (default) or whatsapp
//	TELEGRAM_TOKEN          bot token from @BotFather (PLATFORM=telegram)
//	WHATSAPP_PHONE          the bot's number, digits only, to link it the first time (PLATFORM=whatsapp)
//	WHATSAPP_DB             WhatsApp login session (default /data/whatsapp.db)
//	GEMINI_API_KEY          Google AI Studio key (required)
//	GEMINI_MODEL            Gemini model (default gemini-flash-latest)
//	GEMINI_THINKING         Gemini 3 thinking level: minimal (default), low, medium, high, or off
//	GEMINI_RETRIES          retries when Gemini is unavailable (default 3, i.e. 4 attempts; 0 = off)
//	DB_PATH                 SQLite file (default /data/orderbot.db)
//	DEFAULT_CUTOFF_MINUTES  orders opened without a cutoff close after this (default 30)
//	DEV_IMPERSONATE         1 = testing: "as ali: ..." acts as Ali, "remind" sends the
//	                        payment reminder now (never in real groups)
//	LOG_LEVEL               debug, info (default), warn or error
//	LOG_COLOR               1 = colored logs, 0 = plain (default: colored on a terminal)
//
// Logs: see docs/logging.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata" // Africa/Cairo without OS time zone files

	"orderbot/api"
	"orderbot/bot"
	"orderbot/logx"
	"orderbot/model/gemini"
	"orderbot/store"
)

func main() {
	cairo, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		cairo = time.UTC
	}
	log, err := logx.FromEnv(cairo)
	if err != nil {
		log = logx.New(os.Stderr, logx.Options{Location: cairo})
		log.Error("fatal: bad config", "err", err)
		os.Exit(1)
	}
	if err := run(log); err != nil {
		log.Error("fatal: bot stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		return errors.New("GEMINI_API_KEY must be set (see .env.example)")
	}
	retries, err := intEnv("GEMINI_RETRIES", gemini.DefaultRetries, 0)
	if err != nil {
		return err
	}
	cutoffMinutes, err := intEnv("DEFAULT_CUTOFF_MINUTES", 30, 1)
	if err != nil {
		return err
	}
	dbPath := envOr("DB_PATH", "/data/orderbot.db")
	dev := os.Getenv("DEV_IMPERSONATE") == "1"

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// bot: the chat platform, chosen by config.
	platform, err := bot.New(bot.Config{
		Platform:      os.Getenv("PLATFORM"),
		TelegramToken: os.Getenv("TELEGRAM_TOKEN"),
		WhatsAppDB:    envOr("WHATSAPP_DB", "/data/whatsapp.db"),
		WhatsAppPhone: os.Getenv("WHATSAPP_PHONE"),
		Log:           log,
	})
	if err != nil {
		return err
	}
	log.Info("connecting", "platform", envOr("PLATFORM", "telegram"))
	name, err := platform.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	// model: the LLM.
	model := gemini.New(key, os.Getenv("GEMINI_MODEL"), os.Getenv("GEMINI_THINKING"))
	model.Retries, model.Log = retries, log

	// api: the order logic, with its store.
	st, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", dbPath, err)
	}
	defer st.Close()
	cutoff := time.Duration(cutoffMinutes) * time.Minute
	service, err := api.New(api.Config{Chat: platform, Model: model, Store: st, BotUsername: name, Log: log,
		DevImpersonate: dev, DefaultCutoff: cutoff})
	if err != nil {
		return err
	}
	if dev {
		log.Warn("DEV_IMPERSONATE is on: 'as <name>: ...' messages act as other people. Turn it off for real groups.")
	}
	log.Info("started", "platform", envOr("PLATFORM", "telegram"), "bot", "@"+name, "model", model.Model,
		"thinking", model.Thinking, "retries", model.Retries, "default_cutoff", cutoff, "db", dbPath)

	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				service.Tick(ctx)
			}
		}
	}()
	platform.Run(ctx, service)
	log.Info("stopped", "reason", context.Cause(ctx))
	return nil
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func intEnv(name string, def, min int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min {
		return 0, fmt.Errorf("%s must be a whole number of at least %d, got %q", name, min, v)
	}
	return n, nil
}
