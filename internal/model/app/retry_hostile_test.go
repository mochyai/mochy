package app

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
)

// The wait before a retry is a function of the attempt count alone: an
// upstream cannot stall a call by asking for a huge Retry-After (the
// header is kept in the observation, and a 429 is rate limited with or
// without it). A channel that answers 429 with a year-long Retry-After ten
// times, then serves, is retried ten times with the backoff of each attempt
// (doubling from 500ms up to 32s plus a quarter), and the call ends, in
// synthetic time, after exactly the waits it announced. Production backoff
// and timers; synctest's clock makes the minutes free.
func TestHostileRetryAfterDoesNotStretchTheWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a")
		e.router.opts.backoff = domain.DefaultRetryPolicy().Delay
		replies := failing(domain.MaxRetries, 429, "rate limited")
		for i := range replies {
			replies[i].retryAfter = "999999999"
		}
		e.sender.script["a"] = replies
		log := &noticeLog{}
		start := time.Now()
		got, err := e.run(t, log, false)
		elapsed := time.Since(start)
		if err != nil || got != "ok" {
			t.Fatalf("reply %q, err %v", got, err)
		}
		retries, fallbacks := log.snapshot()
		if len(retries) != domain.MaxRetries || len(fallbacks) != 0 || e.sender.count("a") != domain.MaxRetries+1 {
			t.Fatalf("retries=%d fallbacks=%d sends=%d", len(retries), len(fallbacks), e.sender.count("a"))
		}
		var announced time.Duration
		for i, r := range retries {
			base := min(500*time.Millisecond<<min(i, 6), 32*time.Second)
			if r.Delay < base || r.Delay > base+base/4 {
				t.Fatalf("retry %d waits %v, want %v..%v", i+1, r.Delay, base, base+base/4)
			}
			if statusOf(r.Err) != 429 {
				t.Fatalf("retry %d error = %v, want the 429", i+1, r.Err)
			}
			announced += r.Delay
		}
		if elapsed != announced || announced > time.Duration(domain.MaxRetries)*40*time.Second {
			t.Fatalf("call took %v, announced waits %v", elapsed, announced)
		}
	})
}
