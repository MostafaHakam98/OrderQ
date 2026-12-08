// Command orderbot runs the group order bot: one binary, one container.
//
//	bot (Telegram or WhatsApp)  ->  api (order logic)  ->  model (Gemini or OpenAI-compatible)
//	                                    |
//	                                  store (SQLite)
//
// Environment (the model's is in package model):
//
//	PLATFORM                telegram (default) or whatsapp
//	TELEGRAM_TOKEN          bot token from @BotFather (PLATFORM=telegram)
//	WHATSAPP_PHONE          the bot's number, digits only, to link it the first time (PLATFORM=whatsapp)
//	WHATSAPP_DB             WhatsApp login session (default /data/whatsapp.db)
//	DB_PATH                 SQLite file (default /data/orderbot.db)
//	DEFAULT_CUTOFF_MINUTES  orders opened without a cutoff close after this (default 30)
//	LLM_READS_ALL           1 = send every group message (with the ones before it) to
//	                        the model, not only those that look like orders. Only with
//	                        MODEL_PROVIDER=openai on this machine or the local network
//	DEV_IMPERSONATE         1 = testing: "as ali: ..." acts as Ali, "remind" sends the
//	                        payment reminder now (never in real groups)
//	LOG_LEVEL               debug, info (default), warn or error
//	LOG_COLOR               1 = colored logs, 0 = plain (default: colored on a terminal)
//	ORDERQ_URL              optional: also mirror orders and learned prices to this OrderQ
//	                        server's API root (http://host:8000/api); see package orderq
//	ORDERQ_USERNAME         an OrderQ admin account for the bot (with ORDERQ_URL)
//	ORDERQ_PASSWORD
//
// Logs: see docs/logging.md.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata" // Africa/Cairo without OS time zone files

	"orderbot/api"
	"orderbot/bot"
	"orderbot/logx"
	"orderbot/model"
	"orderbot/orderq"
	"orderbot/store"
)

func main() {
	cairo, err := time.LoadLocation("Africa/Cairo") // embedded by time/tzdata, so it can't be missing
	if err != nil {
		panic(err)
	}
	log, err := logx.FromEnv(cairo)
	if err != nil {
		log = logx.New(os.Stderr, logx.Options{Location: cairo})
		log.Error("fatal: bad config", "err", err)
		os.Exit(1)
	}
	if err := run(log, cairo); err != nil {
		log.Error("fatal: bot stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, loc *time.Location) error {
	llm, err := model.FromEnv(log)
	if err != nil {
		return err
	}
	cutoff := 30 * time.Minute
	if v := os.Getenv("DEFAULT_CUTOFF_MINUTES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return fmt.Errorf("DEFAULT_CUTOFF_MINUTES must be a whole number of at least 1, got %q", v)
		}
		cutoff = time.Duration(n) * time.Minute
	}
	readAll := os.Getenv("LLM_READS_ALL") == "1"
	if readAll {
		if err := checkLocal(llm.Provider, os.Getenv("OPENAI_BASE_URL")); err != nil {
			return fmt.Errorf("LLM_READS_ALL: %w", err)
		}
	}
	dbPath := envOr("DB_PATH", "/data/orderbot.db")
	dev := os.Getenv("DEV_IMPERSONATE") == "1"
	if dev && !api.DevBuild {
		log.Warn("DEV_IMPERSONATE ignored: this is a deploy build, without the testing commands", "fix", "BUILD_TARGET=test in .env, then docker compose up -d --build")
		dev = false
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	platformName := envOr("PLATFORM", "telegram")
	platform, err := bot.New(bot.Config{
		Platform:      platformName,
		TelegramToken: os.Getenv("TELEGRAM_TOKEN"),
		WhatsAppDB:    envOr("WHATSAPP_DB", "/data/whatsapp.db"),
		WhatsAppPhone: os.Getenv("WHATSAPP_PHONE"),
		Log:           log,
	})
	if err != nil {
		return err
	}
	log.Info("connecting", "platform", platformName)
	name, err := platform.Connect(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", dbPath, err)
	}
	defer st.Close()
	var storage api.Store = st
	var mirror *orderq.Store
	if u := os.Getenv("ORDERQ_URL"); u != "" {
		cfg := orderq.Config{URL: u, Username: os.Getenv("ORDERQ_USERNAME"), Password: os.Getenv("ORDERQ_PASSWORD"), Log: log}
		if p, ok := platform.(orderq.Phones); ok {
			cfg.Phones = p // people are matched to OrderQ users by phone number
		}
		// OrderQ is optional: a bad setting leaves the bot working without it.
		if mirror, err = orderq.New(st, cfg); err != nil {
			log.Error("not mirroring to OrderQ: bad setting", "impact", "OrderQ gets no changes; the bot works without it",
				"fix", "check ORDERQ_URL, ORDERQ_USERNAME and ORDERQ_PASSWORD in .env, then restart", "err", err)
		} else {
			storage = mirror
			log.Info("mirroring to OrderQ", "url", u, "as", os.Getenv("ORDERQ_USERNAME"))
		}
	}
	service, err := api.New(api.Config{Chat: platform, Model: llm.Model, Store: storage, BotUsername: name, Location: loc,
		Log: log, DevImpersonate: dev, ReadAll: readAll, DefaultCutoff: cutoff})
	if err != nil {
		return err
	}
	if mirror != nil {
		mirror.ReadPayments(service) // payments marked in OrderQ show in the chat
		go mirror.Run(ctx)
	}
	if readAll {
		log.Info("reading every group message", "model", llm.Name)
	}
	if dev {
		log.Warn("DEV_IMPERSONATE is on: 'as <name>: ...' messages act as other people. Turn it off for real groups.")
	}
	log.Info("started", "platform", platformName, "bot", "@"+name, "provider", llm.Provider,
		"model", llm.Name, "thinking", llm.Thinking, "retries", llm.Retries, "default_cutoff", cutoff, "db", dbPath)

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

// checkLocal makes sure every message stays on this machine or the local
// network: the model must be an OpenAI-compatible server whose address is
// loopback or private.
func checkLocal(provider, baseURL string) error {
	if provider != "openai" {
		return fmt.Errorf("needs a local model (MODEL_PROVIDER=openai), not %s: every message would leave the network", provider)
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("can't read OPENAI_BASE_URL %q", baseURL)
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil {
		return fmt.Errorf("can't resolve %s: %w", u.Hostname(), err)
	}
	for _, ip := range ips {
		if !ip.IsLoopback() && !ip.IsPrivate() {
			return fmt.Errorf("OPENAI_BASE_URL %s is not on this machine or the local network (%s)", baseURL, ip)
		}
	}
	return nil
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
