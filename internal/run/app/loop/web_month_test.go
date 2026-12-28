package loop_test

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// The search month an Epoch records is the month on the process's own
// clock, in its own time zone (the deployment sets TZ for that), not in
// UTC: late on the last day of a month west of UTC it is still that month.
func TestEpochRecordsTheSearchMonthInLocalTime(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "ok", stop: "stop"})
		west := time.FixedZone("UTC-3", -3*60*60)
		h.clock = logicalclock.New(time.Date(2026, time.November, 30, 23, 0, 0, 0, west))
		h.tool(toolsdomain.ToolWebSearch, idem, reply("results"))
		h.mustDrive(app.Ended)
		for _, e := range h.mem.RawEntries() {
			ep, ok := e.Entry.(wire.ContextEpochEntry)
			if !ok {
				continue
			}
			if got := ep.Env.WebMonth; got != "November 2026" {
				t.Fatalf("epoch web month = %q, want %q", got, "November 2026")
			}
			return
		}
		t.Fatal("no ContextEpochEntry written")
	})
}
