// Package bot connects a chat platform to the api. Which platform is used is
// a config choice (PLATFORM=telegram|whatsapp); the api never knows.
package bot

import (
	"context"
	"fmt"
	"log/slog"

	"orderbot/api"
	"orderbot/bot/telegram"
	"orderbot/bot/whatsapp"
)

// Platform is a chat platform. It does what the api asks (api.Chat) and
// delivers incoming messages and reactions to an api.Handler.
type Platform interface {
	api.Chat
	// Connect logs in and returns the bot's own name, used for mentions.
	Connect(ctx context.Context) (string, error)
	// Run delivers events to h until ctx is cancelled.
	Run(ctx context.Context, h api.Handler)
}

// Config selects and configures the platform.
type Config struct {
	Platform      string // "telegram" (default) or "whatsapp"
	TelegramToken string
	WhatsAppDB    string // where the WhatsApp login session is kept
	WhatsAppPhone string // the bot's number, only needed to link the first time
	Log           *slog.Logger
}

// New returns the configured platform.
func New(c Config) (Platform, error) {
	switch c.Platform {
	case "", "telegram":
		if c.TelegramToken == "" {
			return nil, fmt.Errorf("TELEGRAM_TOKEN must be set for PLATFORM=telegram")
		}
		return telegram.New(c.TelegramToken, c.Log), nil
	case "whatsapp":
		return whatsapp.New(c.WhatsAppDB, c.WhatsAppPhone, c.Log)
	default:
		return nil, fmt.Errorf("unknown PLATFORM %q (use telegram or whatsapp)", c.Platform)
	}
}
