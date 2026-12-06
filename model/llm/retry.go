package llm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// DefaultRetries: 1 try + 3 retries = 4 attempts.
const DefaultRetries = 3

// Busy marks an error worth another try: the model is busy, down, or
// couldn't be reached.
type Busy struct{ Err error }

func (b Busy) Error() string { return b.Err.Error() }
func (b Busy) Unwrap() error { return b.Err }

// SendFailed classifies an HTTP request that got no answer: worth another
// try when the connection failed, but not after a timeout (the model already
// had a long time) or once ctx is done.
func SendFailed(ctx context.Context, err error) error {
	var timeout interface{ Timeout() bool }
	if ctx.Err() != nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		return err
	}
	return Busy{Err: err}
}

// BusyStatus says whether an HTTP status means the model is busy or down
// (rate limited, or a server error), so a retry may work.
func BusyStatus(code int) bool { return code == http.StatusTooManyRequests || code >= 500 }

// Retry retries calls that fail with Busy.
type Retry struct {
	Retries int             // retries after the first try; 0 = off
	Backoff []time.Duration // the wait before each retry; the last one repeats
	Log     *slog.Logger
}

// DefaultRetry waits about 2s, 5s, then 10s.
func DefaultRetry() Retry {
	return Retry{Retries: DefaultRetries, Backoff: []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second},
		Log: slog.Default()}
}

// Do runs call until it succeeds, fails with an error that isn't Busy, or
// the retries run out.
func (r Retry) Do(ctx context.Context, call func() error) error {
	for attempt := 0; ; attempt++ {
		err := call()
		var busy Busy
		if !errors.As(err, &busy) {
			return err
		}
		if attempt >= r.Retries {
			return busy.Err
		}
		wait := 5 * time.Second
		if len(r.Backoff) > 0 {
			wait = r.Backoff[min(attempt, len(r.Backoff)-1)]
		}
		if r.Log != nil {
			r.Log.Warn("model busy, retrying", "attempt", fmt.Sprintf("%d/%d", attempt+2, r.Retries+1), "wait", wait, "err", busy.Err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
