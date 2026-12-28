package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/llm"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// fitOutput is the budget to ask for again after a failure, before any
// chunk, of an attempt that asked for its format's own: the one a client's
// OutputTooLong named; zero for any other failure, and once asked for, so
// a second rejection fails as the overflow it classifies as.
func fitOutput(a *attempt, err error) int {
	var fit *OutputTooLong
	if a.maxOutput != 0 || !errors.As(err, &fit) {
		return 0
	}
	return fit.MaxOutput
}

// reopenFitted closes the rejected attempt's usage row and span and starts
// the same candidate again asking for maxOutput, as the old adapter retried
// inside one call: not announced, not the channel's outcome, nothing switches.
func (m *candidateModel) reopenFitted(ctx context.Context, a *attempt, cause error, u usagedomain.TokenUsage,
	input []*llm.Message, maxOutput int) (*attempt, error) {
	a.ended()
	a.endInflight()
	f := a.failure(ctx, cause)
	a.c.r.opts.Metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, "failed", string(f.Class), a.attemptDuration())
	a.finishUsage(a.traceCtx(ctx), u, &f)
	a.endSpan("failed", string(f.Class), f.Status, u, cause)
	return m.start(ctx, a.cand, input, maxOutput, a.mode)
}
