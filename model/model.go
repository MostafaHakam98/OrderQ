// Package model builds the model the environment chooses:
//
//	MODEL_PROVIDER   gemini (default) or openai (any OpenAI-compatible server, e.g. a self-hosted model)
//	MODEL_RETRIES    retries when the model is unavailable (default 3, i.e. 4 attempts; 0 = off)
//	GEMINI_API_KEY   Google AI Studio key (required for gemini)
//	GEMINI_MODEL     Gemini model (default gemini-flash-latest)
//	GEMINI_THINKING  Gemini 3 thinking level: minimal (default), low, medium, high, or off
//	                 (off sends none, so the model uses its own default)
//	OPENAI_BASE_URL  the server's API root, without /chat/completions (required for openai),
//	                 e.g. http://localhost:11434/v1 for Ollama
//	OPENAI_MODEL     model name on that server (required for openai)
//	OPENAI_API_KEY   sent as a Bearer token, if the server needs one
//	OPENAI_THINKING  1 = let reasoning models think first (slower; default off)
//	OPENAI_JSON_SCHEMA  1 = also send the answer's JSON Schema as response_format, for servers
//	                 that hold the model to it (faster, always valid JSON; default off)
package model

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"

	"orderbot/api"
	"orderbot/model/gemini"
	"orderbot/model/llm"
	"orderbot/model/openai"
)

// Model is the configured model and what to log about it.
type Model struct {
	api.Model
	Provider, Name, Thinking string
	Retries                  int
}

// FromEnv builds the model chosen by the environment.
func FromEnv(log *slog.Logger) (Model, error) {
	retries := llm.DefaultRetries
	if v := os.Getenv("MODEL_RETRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Model{}, fmt.Errorf("MODEL_RETRIES must be a whole number of at least 0, got %q", v)
		}
		retries = n
	}
	provider := os.Getenv("MODEL_PROVIDER")
	switch provider {
	case "", "gemini":
		key := os.Getenv("GEMINI_API_KEY")
		if key == "" {
			return Model{}, errors.New("GEMINI_API_KEY must be set (see .env.example)")
		}
		g := gemini.New(key, os.Getenv("GEMINI_MODEL"), os.Getenv("GEMINI_THINKING"))
		g.Retries, g.Log = retries, log
		return Model{g, "gemini", g.Model, g.Thinking, retries}, nil
	case "openai":
		base, name := os.Getenv("OPENAI_BASE_URL"), os.Getenv("OPENAI_MODEL")
		if base == "" || name == "" {
			return Model{}, errors.New("MODEL_PROVIDER=openai needs OPENAI_BASE_URL and OPENAI_MODEL (see .env.example)")
		}
		c := openai.New(base, name, os.Getenv("OPENAI_API_KEY"))
		c.Thinking = os.Getenv("OPENAI_THINKING") == "1"
		if c.JSONSchema = os.Getenv("OPENAI_JSON_SCHEMA") == "1"; c.JSONSchema {
			log.Info("answers held to their JSON Schema (response_format)")
		}
		c.Retries, c.Log = retries, log
		thinking := "off"
		if c.Thinking {
			thinking = "on"
		}
		return Model{c, provider, name, thinking, retries}, nil
	}
	return Model{}, fmt.Errorf("MODEL_PROVIDER must be gemini or openai, got %q", provider)
}
