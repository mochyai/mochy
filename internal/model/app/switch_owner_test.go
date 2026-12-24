package app

import (
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// A switch-now carries its caller; the call's holder, in this process or
// another, only obeys the owner of the call. The same request from the
// call's own owner switches it, so an ignored foreign one is not a request
// that never arrived.
func TestCrossOwnerSwitchNowIgnored(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		who  string
		from kernel.OwnerID
		want []string
	}{
		{"foreign", "bob", []string{"a", "a"}},
		{"own", owner, []string{"a", "b"}},
	} {
		for _, remote := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/remote=%v", tc.who, remote), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newBindEnv(t, "a", "b")
					e.warm("a")
					// Deployment channels and their catalog are visible to both owners.
					e.routes.model.Scope = domain.SystemScope()
					for id, ch := range e.routes.chans {
						ch.Scope = domain.SystemScope()
						e.routes.chans[id] = ch
					}
					e.router.opts.backoff = func(int) time.Duration { return time.Minute }
					e.sender.script["a"] = failing(1, 503, overloaded)
					caller := e.peer(t)
					if !remote {
						caller = e.router
					}
					notices := noticeLog{onRetry: func(Retry) {
						if err := caller.SwitchNow(t.Context(), tc.from, "b1", "m1", "", ""); err != nil {
							t.Errorf("switch from %s: %v", tc.from, err)
						}
						synctest.Wait()
					}}
					got, err := e.run(t, &notices, false)
					if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), tc.want) {
						t.Fatalf("reply=%q err=%v sends=%v, want %v", got, err, e.sender.channels(), tc.want)
					}
				})
			})
		}
	}
}
