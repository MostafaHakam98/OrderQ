package llm

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

type timeoutErr struct{}

func (timeoutErr) Error() string { return "timeout" }
func (timeoutErr) Timeout() bool { return true }

func TestRetry(t *testing.T) {
	r := Retry{Retries: 2, Backoff: []time.Duration{time.Millisecond}}
	ctx := context.Background()
	calls := 0
	failWith := func(errs ...error) func() error {
		calls = 0
		return func() error {
			calls++
			if calls <= len(errs) {
				return errs[calls-1]
			}
			return nil
		}
	}
	refused := &net.OpError{Op: "dial", Err: errors.New("connection refused")}

	// Busy twice, then fine: within 2 retries.
	if err := r.Do(ctx, failWith(SendFailed(ctx, refused), Busy{Err: errors.New("503")})); err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	// Busy three times: the last error, unwrapped.
	busy := errors.New("503")
	if err := r.Do(ctx, failWith(Busy{Err: busy}, Busy{Err: busy}, Busy{Err: busy})); err != busy || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	// A timeout already took long, and other errors won't change: no retry.
	for _, err := range []error{SendFailed(ctx, timeoutErr{}), errors.New("400")} {
		if got := r.Do(ctx, failWith(err)); got == nil || calls != 1 {
			t.Fatalf("%v retried: %d calls", err, calls)
		}
	}
	// Nor once ctx is done.
	done, cancel := context.WithCancel(ctx)
	cancel()
	if err := r.Do(done, failWith(SendFailed(done, refused))); err == nil || calls != 1 {
		t.Fatalf("retried after cancel: %d calls", calls)
	}
}
