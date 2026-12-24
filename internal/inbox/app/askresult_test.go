package app

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
)

// mountApproval is a pending approval to mount machine m1, labelled label
// (empty when the machine has no stored name).
func mountApproval(t *testing.T, label string) domain.Question {
	t.Helper()
	s := domain.AskSpec{Owner: "o1", Branch: "b1", RootBranch: "b1", Run: "r1", RootRun: "r1",
		ToolCallID: "c1", Policy: domain.AwayPolicy{AwayTimeout: time.Minute},
		Intent: domain.AskIntent{Kind: domain.KindApproval,
			Subject: &domain.ApprovalSubject{Kind: domain.MountMachine, Target: "m1", Label: label}}}
	q, _, err := domain.Ask("q1", s, domain.NewPresence(domain.PresenceKey{Owner: "o1", RootRun: "r1"}), t0)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// A mount approval a send-now superseded is read as the user declining:
// the machine stays unmounted and the model gets the refusal's own text, as
// the old system gave it (a superseded prompt settled to its default,
// "decline"). Only a run that ended leaves the question withdrawn.
func TestTextSupersededApprovalReadsAsDeclined(t *testing.T) {
	t.Parallel()
	declined := func(name string) string {
		return `the user declined to let this conversation use their computer "` + name +
			`"; stay on a container or ask the user why access was refused`
	}
	for _, c := range []struct {
		name  string
		label string
		o     domain.Outcome
		want  string
		isErr bool
	}{
		{"superseded", "Alice Mac", domain.Superseded("it1"), declined("Alice Mac"), true},
		{"superseded by no turn", "Alice Mac", domain.Superseded(""), declined("Alice Mac"), true},
		{"superseded unnamed machine", "", domain.Superseded("it1"), declined("m1"), true},
		{"denied", "Alice Mac", domain.Answered(domain.Answer{Verdict: ptr(domain.Deny())}), declined("Alice Mac"), true},
		{"run ended", "Alice Mac", domain.Abandoned(ReasonRunEnded), "The question was withdrawn because the run ended.", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, isErr := Text(mountApproval(t, c.label), c.o)
			if got != c.want || isErr != c.isErr {
				t.Fatalf("Text = %q, %v\nwant   %q, %v", got, isErr, c.want, c.isErr)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }
