package app_test

import (
	"errors"
	"maps"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
)

var p2 = kernel.Principal{Owner: "u2"}

// Every admission names a branch or tree of the caller's own: another
// owner's is domain.ErrForbidden, whatever the branch's state, and nothing
// is written (old prepareRun: ResolveBranch, ResolveThread and
// CreateRunBranch answered biz.ErrForbidden).
func TestAdmissionRefusesAnotherOwner(t *testing.T) {
	t.Parallel()
	type world struct {
		idle, busy, failed kernel.BranchID
		treeID             kernel.TreeID
		node               kernel.NodeID
		no                 int64
	}
	cases := []struct {
		name string
		do   func(a *runapp.Admission, sn *runapp.SendNow, w world) error
	}{
		{"send on an idle branch", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.Send(ctx, p2, runapp.SendInput{Branch: w.idle, Key: "x1", Message: text("hi")})
			return err
		}},
		{"send on a busy branch", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.Send(ctx, p2, runapp.SendInput{Branch: w.busy, Key: "x1", Message: text("hi")})
			return err
		}},
		{"queue on a branch", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.Send(ctx, p2, runapp.SendInput{Branch: w.idle, Key: "x1", Message: text("hi"), Queue: true})
			return err
		}},
		{"send now on a busy branch", func(_ *runapp.Admission, sn *runapp.SendNow, w world) error {
			_, err := sn.Do(ctx, p2, runapp.SendInput{Branch: w.busy, Key: "x1", Message: text("hi")})
			return err
		}},
		// The owner's run takes no images: the refusal must not tell.
		{"send now with an image on a busy branch", func(_ *runapp.Admission, sn *runapp.SendNow, w world) error {
			own := keyImage("u/" + string(p2.Owner) + "/images/uploaded/a.png")
			_, err := sn.Do(ctx, p2, runapp.SendInput{Branch: w.busy, Key: "x1", Message: withImages(own)})
			return err
		}},
		{"continue", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.ContinueRun(ctx, p2, w.failed, "x1")
			return err
		}},
		{"regenerate", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.Regenerate(ctx, p2, runapp.RegenerateInput{Branch: w.idle, Key: "x1"})
			return err
		}},
		{"regenerate naming the tree and a message", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.Regenerate(ctx, p2, runapp.RegenerateInput{Branch: w.idle, Tree: w.treeID, AtNo: w.no, Key: "x1"})
			return err
		}},
		{"fork at a node", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.AdmitRun(ctx, p2, runapp.AdmitRunInput{Target: domain.Fork(w.treeID, w.node), Key: "x1", Message: text("hi")})
			return err
		}},
		{"fork at a message number", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.AdmitRun(ctx, p2, runapp.AdmitRunInput{Target: domain.ForkAtNo(w.treeID, w.no), Key: "x1", Message: text("hi")})
			return err
		}},
		{"fork from the root", func(a *runapp.Admission, _ *runapp.SendNow, w world) error {
			_, err := a.AdmitRun(ctx, p2, runapp.AdmitRunInput{Target: domain.ForkFromRoot(w.treeID), Key: "x1", Message: text("hi")})
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				withModel(t, r)
				idle := r.idle(t, "1")
				busy := r.send(t, r.idle(t, "2").Branch, "busy").Branch
				w := world{idle: idle.Branch, busy: busy, failed: r.failedTurn(t, "3").Branch, treeID: idle.Tree,
					node: lastNode(t, r, idle.Branch), no: firstNo(t, r.fx, idle.Branch)}
				before := tableRows(t, r.DB)
				a := r.imageAdmission(ownKeys{}, textOnly{declared: true})
				err := c.do(a, runapp.NewSendNow(a), w)
				if !errors.Is(err, domain.ErrForbidden) {
					t.Fatalf("err = %v, want ErrForbidden", err)
				}
				if after := tableRows(t, r.DB); !maps.Equal(after, before) {
					t.Fatalf("a refused admission wrote rows: %+v, before %+v", after, before)
				}
			})
		})
	}
}
