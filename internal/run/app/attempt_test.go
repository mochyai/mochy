package app_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/tool"
)

// admitOn admits a user run on a new tree and claims its attempt lease.
func (r *rig) admitOn(t *testing.T, key string) (runapp.AdmitOutput, kernel.LeaseRef) {
	t.Helper()
	out, err := r.admission().AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(),
		Key: domain.AdmitKey(key), Message: text(key)})
	if err != nil {
		t.Fatal(err)
	}
	return out, r.lease(t, out.Run)
}

func drivesDone(loop.DriveInput) (loop.DriveResult, error) { return ended(ldomain.OutcomeDone), nil }

func (r *rig) attempt(t *testing.T, a runapp.Attempt) runapp.AttemptResult {
	t.Helper()
	res, err := r.attempts().RunAttempt(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunAttemptTakeover(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, first := r.admitOn(t, "k1")
		run := out.Run
		var second kernel.LeaseRef
		drives := 0
		r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
			drives++
			if drives == 1 {
				return loop.DriveResult{}, errors.New("process crashed mid-drive")
			}
			if in.Spec.Lease != second || in.Spec.RootRun != run || in.Spec.RootBranch != out.Branch || in.Spec.ParentRun != "" {
				t.Errorf("drive input = %+v", in)
			}
			return drivesDone(in)
		}
		if _, err := r.attempts().RunAttempt(ctx, runapp.Attempt{Run: run, Lease: first}); err == nil {
			t.Fatal("crashed attempt must fail")
		}
		if s := r.run(t, run); s.State != execdomain.StateLive {
			t.Fatalf("state after crash = %s", s.State)
		}
		second = steal(t, r.fx, first.Key, "")
		if res := r.attempt(t, runapp.Attempt{Run: run, Lease: second}); res.Kind != runapp.ResultDone {
			t.Fatalf("takeover result = %+v", res)
		}
		if s := r.run(t, run); !s.Ended() || s.Outcome != domain.Completed() {
			t.Fatalf("run = %+v", s)
		}
		// The old attempt's lease is fenced off; a re-claim after the end is Done.
		if res := r.attempt(t, runapp.Attempt{Run: run, Lease: first}); res.Kind != runapp.ResultDone || drives != 2 {
			t.Fatalf("re-claim = %+v after %d drives", res, drives)
		}
	})
}

func TestRunAttemptLostLease(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, first := r.admitOn(t, "k1")
		steal(t, r.fx, first.Key, "") // another instance took over
		r.drive = drivesDone
		if res := r.attempt(t, runapp.Attempt{Run: out.Run, Lease: first}); res.Kind != runapp.ResultLost {
			t.Fatalf("result = %+v", res)
		}
		if r.run(t, out.Run).Ended() {
			t.Fatal("a fenced attempt ended the run")
		}
	})
}

func TestRunAttemptCancel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		canceled bool // committed before the claim
		race     bool // committed during the drive
		drive    ldomain.OutcomeKind
		want     execdomain.Outcome
	}{
		{"canceled before claim ends without driving", true, false, "", domain.Stopped()},
		{"cancel wins over a racing completion", false, true, ldomain.OutcomeDone, domain.Stopped()},
		{"failure without cancel", false, false, ldomain.OutcomeFailed, domain.Failed(runevent.FailureRateLimited)},
		{"budget", false, false, ldomain.OutcomeBudgetExhausted, domain.BudgetExhausted()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				out, lease := r.admitOn(t, "k1")
				cancel := func() {
					if _, err := r.Exec.Cancel(ctx, execapp.CancelCmd{Owner: owner, ID: out.Exec, Reason: execdomain.UserStop}); err != nil {
						t.Errorf("Cancel: %v", err)
					}
				}
				r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
					if tt.canceled {
						t.Fatal("drove a canceled run")
					}
					if tt.race {
						stopUnseen(t, r, out.Exec)
					}
					res := ended(tt.drive)
					res.Outcome.Failure = runevent.FailureRateLimited
					return res, nil
				}
				if tt.canceled {
					cancel()
				}
				if res := r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease}); res.Kind != runapp.ResultDone {
					t.Fatalf("result = %+v", res)
				}
				// The run end fills in a failure's text; the kind is what the
				// attempt decided.
				got := r.run(t, out.Run).Outcome
				if got.Status != tt.want.Status || got.FailureKind != tt.want.FailureKind {
					t.Fatalf("outcome = %+v, want %+v", got, tt.want)
				}
			})
		})
	}
}

// stopUnseen commits a user stop on exec's row as a peer process would,
// before its wake-up reaches this process's StopWatch: only the run end's
// read of the root row sees it.
func stopUnseen(t *testing.T, r *rig, exec kernel.ExecID) {
	t.Helper()
	err := r.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE execution_executions SET state = 'stopping', cancel_reason = ?,
			version = version + 1 WHERE id = ?`, string(execdomain.UserStop), string(exec))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A user stop cancels the attempt ctx before the drive returns stopped;
// the stopped end still commits under the lease.
func TestRunAttemptStopCancelsCtx(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, lease := r.admitOn(t, "k1")
		actx, stop := context.WithCancel(ctx)
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			stop()
			return loop.DriveResult{Kind: loop.Stopped}, nil
		}
		res, err := r.attempts().RunAttempt(actx, runapp.Attempt{Run: out.Run, Lease: lease})
		if err != nil || res.Kind != runapp.ResultDone {
			t.Fatalf("RunAttempt = %+v, %v; want done", res, err)
		}
		if got := r.run(t, out.Run).Outcome; got != domain.Stopped() {
			t.Fatalf("outcome = %+v, want stopped", got)
		}
	})
}

func TestRunAttemptYield(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, lease := r.admitOn(t, "k1")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return loop.DriveResult{Kind: loop.Yielded}, nil }
		if res := r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease}); res.Kind != runapp.ResultRetry {
			t.Fatalf("result = %+v", res)
		}
		if r.run(t, out.Run).State != execdomain.StateLive {
			t.Fatal("a yielded run must stay live")
		}
	})
}

// A run waiting on its question is driven like any other: the loop's fold
// parks it while the question is open, and the item sleeps past WaitGen
// with the run still live and nothing stored about why. Once the
// question is answered the next attempt drives it to its end.
func TestRunAttemptQuestion(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		w, in, res := parked(t, r.fx)
		q, _ := question(t, r.fx, w, res)
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			return loop.DriveResult{Kind: loop.Parked, Outcome: ldomain.AttemptOutcome{Waiting: []ldomain.CallKey{{Node: "a1"}}}}, nil
		}
		if got := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: in.Lease, WaitGen: 4}); got.Kind != runapp.ResultWait || got.WaitGen != 4 {
			t.Fatalf("open question result = %+v", got)
		}
		if s := r.run(t, w.Ref.Run); s.State != execdomain.StateLive {
			t.Fatalf("waiting run = %+v, want live", s)
		}
		approve := inboxdomain.Answer{Verdict: &inboxdomain.Verdict{}}
		if _, err := questions(r.fx).Answer(ctx, p1, q.ID(), approve); err != nil {
			t.Fatal(err)
		}
		r.drive = drivesDone
		if got := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: in.Lease}); got.Kind != runapp.ResultDone {
			t.Fatalf("settled result = %+v", got)
		}
		if s := r.run(t, w.Ref.Run); !s.Ended() || s.Outcome != domain.Completed() {
			t.Fatalf("run = %+v", s)
		}
	})
}

// A park with no call to wait on still waits: the item sleeps until a
// wake, and the run is left live.
func TestRunAttemptParkWithoutCall(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, lease := r.admitOn(t, "k1")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return loop.DriveResult{Kind: loop.Parked}, nil }
		got := r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease, WaitGen: 2})
		if got.Kind != runapp.ResultWait || got.WaitGen != 2 || r.run(t, out.Run).State != execdomain.StateLive {
			t.Fatalf("RunAttempt = %+v, run %+v; want wait on a live run", got, r.run(t, out.Run))
		}
	})
}

// The loop gets the run's frozen config field by field, its lineage, its
// admit key and the drain signal; a config snapshot it cannot decode fails
// the attempt before the loop runs.
func TestDriveInMapsTheRun(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		tools := true
		textOnly := []modeldomain.Modality{modeldomain.ModalityText}
		img := &modeldomain.ImageCapabilities{AspectRatios: []string{"1:1"}, MaxN: 1}
		cfg := agentdomain.RunConfig{Model: "m1", Thinking: kernel.ThinkingLevel("high"), Instructions: "be brief",
			Mode: agentdomain.ModeAgent, ToolGroups: []string{"fs"},
			Source: agentdomain.PresetRef{Kind: agentdomain.RefUser, ID: "writer", Version: 2},
			ModelFacts: agentdomain.ModelFacts{Key: "m1-key", Name: "M1", In: textOnly, Out: textOnly, SupportsTools: &tools,
				Image: img, Instructions: "model supplement"}}
		body, err := agentapp.EncodeRunConfig(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.config.Body = body
		out, lease := r.admitOn(t, "k1")
		drain := make(chan struct{})
		var got loop.DriveInput
		r.drive = func(in loop.DriveInput) (loop.DriveResult, error) { got = in; return ended(ldomain.OutcomeDone), nil }
		deps := r.attemptDeps()
		deps.Drain = drain
		if _, err := runapp.NewAttempts(deps).RunAttempt(ctx, runapp.Attempt{Run: out.Run, Lease: lease}); err != nil {
			t.Fatal(err)
		}
		s := r.run(t, out.Run)
		want := loop.AttemptSpec{Run: out.Run, Exec: out.Exec, Owner: s.Owner, Tree: s.Tree, Branch: out.Branch, Kind: string(domain.KindUser),
			SourceKind: "user", SourceID: "writer", RootRun: out.Run,
			RootBranch: out.Branch, AdmitKey: string(s.AdmitKey), AdmittedAt: s.AdmittedAt, Lease: lease,
			Config: loop.AttemptConfig{Agent: "writer", Mode: "agent", Model: "m1", ModelKey: "m1-key", ModelName: "M1",
				Thinking: "high", Instructions: "be brief", ModelInstructions: "model supplement",
				Caps: modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: textOnly, Out: textOnly},
					SupportsTools: &tools, Image: img},
				Selection: tool.Selection{Mode: "agent", Groups: []string{"fs"}}, FgWindow: time.Minute}}
		if !reflect.DeepEqual(got.Spec, want) || got.Drain != (<-chan struct{})(drain) {
			t.Fatalf("spec = %+v\nwant %+v", got.Spec, want)
		}
		r.config.Body = []byte("x")
		out, lease = r.admitOn(t, "k2")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			t.Fatal("drove a bad config")
			return loop.DriveResult{}, nil
		}
		if _, err := r.attempts().RunAttempt(ctx, runapp.Attempt{Run: out.Run, Lease: lease}); !errors.Is(err, agentapp.ErrInvalidSnapshot) {
			t.Fatalf("bad config: %v", err)
		}
	})
}

type secondGetEnded struct {
	runapp.RunStore
	gets int
}

func (s *secondGetEnded) Get(ctx context.Context, id kernel.RunID) (domain.Record, error) {
	rec, err := s.RunStore.Get(ctx, id)
	s.gets++
	if err == nil && s.gets == 2 {
		rec.State = execdomain.StateEnded
	}
	return rec, err
}

// RunAttempt sets Ended only when its own EndRun committed work's EndTx: true
// on a normal end, false when the run was already ended before driving
// (AttemptDone) or found already ended after EndRun hit ErrCanceled.
func TestRunAttemptEndedFlag(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		out, lease := r.admitOn(t, "k1")
		r.drive = drivesDone
		res := r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease})
		if res.Kind != runapp.ResultDone || !res.Ended {
			t.Fatalf("normal end = %+v, want ResultDone with Ended=true", res)
		}

		// Re-claiming an already-ended run returns ResultDone without calling EndRun.
		res = r.attempt(t, runapp.Attempt{Run: out.Run, Lease: lease})
		if res.Kind != runapp.ResultDone || res.Ended {
			t.Fatalf("already-ended attempt = %+v, want ResultDone with Ended=false", res)
		}

		// EndRun returns ErrCanceled when a concurrent stop lands mid-drive; if
		// re-reading the run finds it already ended, EndTx did not run here.
		out2, lease2 := r.admitOn(t, "k2")
		sg := &secondGetEnded{}
		r.runs = func(s runapp.RunStore) runapp.RunStore {
			sg.RunStore = s
			return sg
		}
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			stopUnseen(t, r, out2.Exec)
			return ended(ldomain.OutcomeDone), nil
		}
		res = r.attempt(t, runapp.Attempt{Run: out2.Run, Lease: lease2})
		if sg.gets != 2 || res.Kind != runapp.ResultDone || res.Ended {
			t.Fatalf("canceled-then-ended = %+v (gets=%d), want ResultDone with Ended=false", res, sg.gets)
		}
	})
}
