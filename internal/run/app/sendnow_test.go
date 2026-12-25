package app_test

import (
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// sendNowCase is the branch a send-now case sends on: its run (empty on an
// idle branch), the run's question when it waits on one, its delegated
// child when it waits on one, and the attempt item's wait generation
// before the send.
type sendNowCase struct {
	branch kernel.BranchID
	run    kernel.RunID
	q      func() inboxdomain.Question
	child  kernel.ExecID
	gen    workdomain.WaitGen
}

// Send-now never changes the run's state: it queues the message, moves
// the foreground delegations to the background and supersedes the
// questions, and wakes the run's item only when it did either.
func TestSendNow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		setup     func(t *testing.T, r *rig) sendNowCase
		woken     bool
		supersede bool
	}{
		{"idle branch sends", func(t *testing.T, r *rig) sendNowCase {
			return sendNowCase{branch: r.idle(t, "1").Branch}
		}, false, false},
		{"fresh run only queues", func(t *testing.T, r *rig) sendNowCase {
			out, _ := r.admitOn(t, "k1")
			return sendNowCase{branch: out.Branch, run: out.Run}
		}, false, false},
		{"waiting on a question supersedes and wakes", func(t *testing.T, r *rig) sendNowCase {
			w, _, res := parked(t, r.fx)
			return sendNowCase{branch: w.Branch, run: w.Ref.Run,
				q: func() inboxdomain.Question { q, _ := question(t, r.fx, w, res); return q }}
		}, true, true},
		{"waiting on a delegation backgrounds and wakes", func(t *testing.T, r *rig) sendNowCase {
			w := answered(t, r.fx, "1")
			park := delegationPark(t, w.Ref.Run, "c1")
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
			r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease})
			return sendNowCase{branch: w.Branch, run: w.Ref.Run, child: park.Outcome.Delegations[0].Exec}
		}, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				c := tt.setup(t, r)
				if c.run != "" {
					c.gen = attemptItem(t, r.fx, c.run).WaitGen
				}
				before := r.runCount(t)
				out, err := r.sendNow().Do(ctx, p1, runapp.SendInput{Branch: c.branch, Key: "now", Message: text("stop, do this")})
				if err != nil {
					t.Fatal(err)
				}
				if c.run == "" {
					if out.Queued || r.runCount(t) != before+1 || r.run(t, out.Run).State != execdomain.StateLive {
						t.Fatalf("idle send-now must admit: %+v", out)
					}
					return
				}
				s := r.run(t, c.run)
				if out.Run != c.run || s.State != execdomain.StateLive || !out.Queued || r.pendingTurns(t, c.branch) == 0 {
					t.Fatalf("out = %+v, run = %+v, pending %d", out, s, r.pendingTurns(t, c.branch))
				}
				if tt.supersede && concluded(t, r.fx, c.q()).Kind != inboxdomain.OutcomeSuperseded {
					t.Fatal("question not superseded")
				}
				if woken := attemptItem(t, r.fx, c.run).WaitGen > c.gen; woken != tt.woken {
					t.Fatalf("parent attempt woken %t, want %t", woken, tt.woken)
				}
				if c.child != "" && execution(t, r.fx, c.child).Delivery() != execdomain.Background {
					t.Fatal("delegation still in the foreground")
				}
			})
		})
	}
}

// TakeOver (PATCH deliver=now on a busy branch): a run waiting on a
// question has it superseded and no message queued; an idle branch is
// left to its wake.
func TestSendNowTakeOver(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		u := r.sendNow()
		idle := r.idle(t, "0")
		if err := u.TakeOver(ctx, p1, idle.Branch); err != nil {
			t.Fatalf("idle branch: %v", err)
		}
		w, _, res := parked(t, r.fx)
		pending := r.pendingTurns(t, w.Branch)
		if err := u.TakeOver(ctx, p1, w.Branch); err != nil {
			t.Fatal(err)
		}
		q, _ := question(t, r.fx, w, res)
		if o := concluded(t, r.fx, q); o.Kind != inboxdomain.OutcomeSuperseded || r.pendingTurns(t, w.Branch) != pending {
			t.Fatalf("question %+v, %d pending", o, r.pendingTurns(t, w.Branch))
		}
		if s := r.run(t, w.Ref.Run); s.State != execdomain.StateLive {
			t.Fatalf("run %s, want live", s.State)
		}
		if err := u.TakeOver(ctx, kernel.Principal{Owner: "o2"}, w.Branch); err == nil {
			t.Fatal("someone else took over the run")
		}
	})
}

// Busy-branch SendNow enforces the same early-stop, non-agent file attachment,
// and EnvPolicy isolation guards as admit_tx.go.
func TestSendNowBusyBranchParity(t *testing.T) {
	t.Parallel()

	t.Run("early stop cancels busy SendNow", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			out, _ := r.admitOn(t, "k-busy")
			stopKey := domain.AdmitKey("k-stopped-before-sendnow")
			execID := domain.UserRootExec(p1.Owner, stopKey)
			if res, err := r.Exec.Cancel(ctx, execapp.CancelCmd{Owner: p1.Owner, ID: execID, Reason: execdomain.UserStop}); err != nil || !res.Early {
				t.Fatalf("Cancel early = %+v, %v", res, err)
			}
			_, err := r.sendNow().Do(ctx, p1, runapp.SendInput{
				Branch:  out.Branch,
				Key:     stopKey,
				Message: text("should be rejected by early stop"),
			})
			if !errors.Is(err, domain.ErrRunCancelled) {
				t.Fatalf("SendNow with early stop = %v, want ErrRunCancelled", err)
			}
			if r.pendingTurns(t, out.Branch) != 0 {
				t.Fatalf("rejected early-stop turn leaked onto inbox")
			}
		})
	})

	t.Run("file attachment rejected on non-agent busy run", func(t *testing.T) {
		t.Parallel()
		cat := testCatalog()
		oneRig(t, func(t *testing.T, r *rig) {
			r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat})
			r.config.Mode = agentdomain.ModeChat
			a := r.imageAdmission(ownKeys{}, cat)
			out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
				Target:  domain.NewTree(),
				Key:     "k-chat-busy",
				Message: text("hello"),
			})
			if err != nil {
				t.Fatal(err)
			}
			fileKey := "u/" + string(p1.Owner) + "/o/doc.pdf"
			filePart := schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeFileURL,
				File: &schema.MessageInputFile{
					MessagePartCommon: schema.MessagePartCommon{MIMEType: "application/pdf"},
				},
			}
			msg.SetInputBlobKey(&filePart, fileKey)
			fileMsg := &msg.Message{
				Role: schema.User,
				UserInputMultiContent: []schema.MessageInputPart{
					{Type: schema.ChatMessagePartTypeText, Text: "read this"},
					filePart,
				},
			}
			_, err = runapp.NewSendNow(a).Do(ctx, p1, runapp.SendInput{
				Branch:  out.Branch,
				Key:     "k-chat-file",
				Message: fileMsg,
			})
			if !errors.Is(err, runapp.ErrUnsupportedContent) {
				t.Fatalf("SendNow file on chat busy run = %v, want ErrUnsupportedContent", err)
			}
			if r.pendingTurns(t, out.Branch) != 0 {
				t.Fatalf("rejected file turn leaked onto inbox")
			}
		})
	})

	t.Run("EnvPolicy isolated mismatch rejected on personal busy branch", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			out, _ := r.admitOn(t, "k-pers-busy")
			_, err := r.sendNow().Do(ctx, p1, runapp.SendInput{
				Branch:    out.Branch,
				Key:       "k-iso-mismatch",
				Message:   text("try isolated on personal"),
				EnvPolicy: agentdomain.EnvPolicyIsolated,
			})
			if !errors.Is(err, runapp.ErrEnvPolicyMismatch) {
				t.Fatalf("SendNow EnvPolicy=isolated on personal busy branch = %v, want ErrEnvPolicyMismatch", err)
			}
			if r.pendingTurns(t, out.Branch) != 0 {
				t.Fatalf("rejected EnvPolicy turn leaked onto inbox")
			}
		})
	})

	t.Run("reusing an existing run admit key on busy branch returns ErrAdmitKeyTaken", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			out, _ := r.admitOn(t, "k-run-existing")
			_, err := r.sendNow().Do(ctx, p1, runapp.SendInput{
				Branch:  out.Branch,
				Key:     "k-run-existing",
				Message: text("reused key"),
			})
			if !errors.Is(err, runapp.ErrAdmitKeyTaken) {
				t.Fatalf("SendNow with existing run key = %v, want ErrAdmitKeyTaken", err)
			}
			if r.pendingTurns(t, out.Branch) != 0 {
				t.Fatalf("rejected reused-key turn leaked onto inbox")
			}
		})
	})
}
