package app_test

import (
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// wrapped checks the model sees a task notice as untrusted data: the
// assertion of the old background_test.go wake input.
func wrapped(t *testing.T, got, output, source, status string) {
	t.Helper()
	if !strings.HasPrefix(got, "<system-reminder") {
		t.Fatalf("notice text %q is not wrapped", got)
	}
	for _, want := range []string{output, `source="` + source + `"`, `status="` + status + `"`,
		`content="data"`, `trust="untrusted"`} {
		if !strings.Contains(got, want) {
			t.Errorf("notice text %q lacks %q", got, want)
		}
	}
}

// A background tool completion reaches the model as a wrapped user node.
func TestAwaitNoticeReachesModelWrapped(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		isErr  bool
		status string
	}{
		{"completed", false, "completed"},
		{"error result", true, "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				w, exec, in := awaiting(t, d)
				if err := complete(d, w, exec, in, "probe done", tc.isErr); err != nil {
					t.Fatal(err)
				}
				// awaiting leaves call 1 open, so the branch refuses a claim
				// here; the text is what ClaimInputs puts in the user node it
				// appends for the item (run/app/loop's DeliveredNodes).
				ns := notices(t, d, w.Branch)
				if len(ns) != 1 {
					t.Fatalf("notices %+v, want one", ns)
				}
				wrapped(t, ns[0].ModelText(), "probe done", "background_task:"+string(exec), tc.status)
			})
		})
	}
}

// failChild claims the child's item and ends it failed before it answers.
func failChild(t *testing.T, d fx, child rundomain.Record) {
	t.Helper()
	in := claim(t, d, child.ID, time.Minute)
	w := runWrite(t, d, child.ID, in.Lease)
	open(t, d, w)
	p := endPlan(t, d, child.ID, in.Lease, rundomain.Failed(runevent.FailureUnavailable))
	if err := d.Stores.EndRun(ctx, p); err != nil {
		t.Fatal(err)
	}
}

// A background delegated child's notice carries its report (old
// formatSubagentResult): its answer, or the error the user saw when it
// has none, with source and status. Like any task output it is escaped as
// data, its <result> wrapper included.
func TestRunEndBackgroundChildNotice(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		end    func(*testing.T, fx, rundomain.Record)
		status string
		output string
	}{
		{"answered", func(t *testing.T, d fx, c rundomain.Record) { endChild(t, d, c) }, "completed", "&lt;result&gt;\nok c1\n&lt;/result&gt;"},
		{"failed", failChild, "failed", "status: error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				w, _, child := delegated(t, d)
				err := d.Exec.SetDelivery(ctx, execapp.SetDeliveryCmd{ID: child.Exec(), D: execdomain.Background})
				if err != nil {
					t.Fatal(err)
				}
				tc.end(t, d, child)
				ns := notices(t, d, w.Branch)
				if len(ns) != 1 {
					t.Fatalf("parent notices %+v, want one", ns)
				}
				source := "background_task:" + string(child.Exec())
				if n := ns[0].Content().Notice; n.Source != source || n.Status != tc.status {
					t.Fatalf("notice %+v, want %s %s", n, source, tc.status)
				}
				w.Expected = head(t, d, w.Branch)
				items := pending(t, d, w.Branch, inboxdomain.RoundBoundary)
				got, err := writes(d).ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: items}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				// The parent's own next_call turn joins at the boundary too.
				last, _ := got.Entries[len(got.Entries)-1].Entry.(wire.Node)
				if len(got.Entries) != len(items) || last.Role != wire.RoleUser || len(last.Parts) != 1 {
					t.Fatalf("claimed %+v, want the notice last", got.Entries)
				}
				wrapped(t, last.Parts[0].(wire.Text).Text, tc.output, source, tc.status)
			})
		})
	}
}
