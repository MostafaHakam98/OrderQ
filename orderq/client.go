package orderq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// client talks to OrderQ's REST API as one admin account.
type client struct {
	base     string // the API root, ending in /api
	username string
	password string
	http     *http.Client
	token    string
}

// apiError is a reply OrderQ refused.
type apiError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *apiError) Error() string {
	body := e.Body
	if len(body) > 300 {
		body = body[:300] + "…"
	}
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, body)
}

func isStatus(err error, status int) bool {
	e, ok := err.(*apiError)
	return ok && e.Status == status
}

func (c *client) login(ctx context.Context) error {
	var out struct {
		Access string `json:"access"`
	}
	if err := c.send(ctx, http.MethodPost, "/auth/login/", map[string]string{"username": c.username, "password": c.password}, &out, false); err != nil {
		return fmt.Errorf("log in to OrderQ as %s: %w", c.username, err)
	}
	c.token = out.Access
	return nil
}

// do sends body as JSON (if not nil) and reads the reply into out (if not
// nil), logging in first, and again once if the token expired.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	if c.token == "" {
		if err := c.login(ctx); err != nil {
			return err
		}
	}
	err := c.send(ctx, method, path, body, out, true)
	if isStatus(err, http.StatusUnauthorized) {
		if err := c.login(ctx); err != nil {
			return err
		}
		err = c.send(ctx, method, path, body, out, true)
	}
	return err
}

func (c *client) send(ctx context.Context, method, path string, body, out any, auth bool) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := path
	if !strings.HasPrefix(path, "http") {
		u = c.base + path
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &apiError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: unreadable reply: %w", method, path, err)
	}
	return nil
}

// list reads every page of a list endpoint into out (a pointer to a slice).
// Some endpoints are paginated ({"results": [...], "next": url}), others
// return the list itself.
func (c *client) list(ctx context.Context, path string, query url.Values, out any) error {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var all []json.RawMessage
	for path != "" {
		var raw json.RawMessage
		if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
			return err
		}
		if len(raw) > 0 && raw[0] == '[' {
			var items []json.RawMessage
			if err := json.Unmarshal(raw, &items); err != nil {
				return err
			}
			all = append(all, items...)
			break
		}
		var page struct {
			Results []json.RawMessage `json:"results"`
			Next    *string           `json:"next"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		all = append(all, page.Results...)
		path = ""
		if page.Next != nil {
			path = *page.Next
		}
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
