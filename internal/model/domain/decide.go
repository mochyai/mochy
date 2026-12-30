package domain

import "github.com/mochyai/mochy/internal/kernel"

// Verdict is what one failed model call leads to.
type Verdict int

const (
	// End ends the call with its error: nothing a retry or another channel
	// can change (a stop, a request that cannot be built, a request too
	// long for the window).
	End Verdict = iota
	// Retry calls the same channel again after a backoff.
	Retry
	// Switch gives the channel up and moves the call to the next one.
	Switch
	// Stop gives the channel up and ends the run on it: switching by hand
	// without the user's word, or no channel left.
	Stop
)

// FallbackReason is why a call left a channel, as provider_fallback names it.
type FallbackReason string

const (
	ReasonRetriesExhausted  FallbackReason = "retries_exhausted"
	ReasonSkipped           FallbackReason = "skipped"
	ReasonDecryptFailed     FallbackReason = "decrypt_failed"
	ReasonModelCreateFailed FallbackReason = "model_create_failed"
	// ReasonFileUnsupported: this candidate cannot encode an attachment.
	// Another candidate may be able to, and this is not a health failure.
	ReasonFileUnsupported FallbackReason = "file_unsupported"
	// ReasonChannelUnavailable: the channel the branch recorded can no
	// longer serve (deleted, disabled, unbound).
	ReasonChannelUnavailable FallbackReason = "channel_unavailable"
	// ReasonCreditsExhausted: the owner's balance on the channel is used
	// up; no retry adds to it.
	ReasonCreditsExhausted FallbackReason = "credits_exhausted"
	// ReasonPrivateNetwork: the deployment refuses to dial the channel's
	// address (a private network in the cloud form) on every attempt.
	ReasonPrivateNetwork FallbackReason = "private_network"
	// ReasonMachineUnavailable: the user's computer the channel sends from
	// could not send on any retry (offline, revoked, a client too old, at
	// its limit).
	ReasonMachineUnavailable FallbackReason = "machine_unavailable"
	// ReasonSlowTTFT: the channel took too long before producing its first
	// output token and was automatically switched away from.
	ReasonSlowTTFT FallbackReason = "slow_ttft"
	// ReasonFirstFrameTimeout: the channel produced no output token before
	// the configured first-frame timeout redline expired.
	ReasonFirstFrameTimeout FallbackReason = "first_frame_timeout"
	// ReasonSendTimeout: the send-protection budget expired before the request
	// finished writing (or an early response head arrived); the channel is
	// left without retrying or blaming it.
	ReasonSendTimeout FallbackReason = "send_timeout"
)

// StopKind is how a run stopped on its channels, as run_stopped names it.
type StopKind string

const (
	// StopChannelFailed: switching by hand, the channel is spent and another
	// is left; the run waits for the user to switch.
	StopChannelFailed StopKind = "channel_failed"
	// StopAllChannels: no channel is left after the ones the call tried.
	StopAllChannels StopKind = "all_channels_failed"
)

// Failure is what one failed call says about itself.
type Failure struct {
	Class FailureClass
	// Setup is a channel that cannot serve for a cause no retry changes:
	// a key that does not decrypt, a client that cannot be built.
	Setup FallbackReason
	// Local is a request that failed before any round trip, in a way no
	// channel changes (an image that cannot be read, a request the SDK
	// cannot build).
	Local bool
	// LinkRefused is an upstream that could not fetch a signed image link.
	LinkRefused bool
	// Skipped is the user's switch away from the channel, during the wait
	// before a retry or the call itself.
	Skipped bool
	// FaultBeforeSkip: this same attempt had already failed when a switch
	// interrupted reading the error body or settling usage.
	FaultBeforeSkip bool
	// Infra is this deployment's own storage failing before the request
	// was sent (the usage row or the balance could not be read): the
	// channel is not at fault, so it is retried but never given up or
	// blamed.
	Infra bool
	// Path is a failure of where the request is sent from, not of the
	// channel, and why the call leaves once its retries are spent: the
	// user's computer could not send (ReasonMachineUnavailable) or lost
	// the exchange (ReasonRetriesExhausted). Every channel sent from there
	// fails with it, and none is blamed.
	Path FallbackReason
	// ExecutorLost marks a mid-flight disconnect of the user's computer after
	// the request was dispatched (egress.ReasonExecutorLost). When paired with
	// HardTimeout or SendTimeout in automatic mode, Decide enters reconnect
	// recovery retry before falling over to a backup channel.
	ExecutorLost bool
	// InGrace marks a reconnect-retry attempt that timed out while the user's
	// computer was still inside its reconnect grace window
	// (egress.ReasonDispatchTimeout). Decide keeps retrying for reconnect until
	// GraceExpired or budget exhaustion.
	InGrace bool
	// GraceExpired marks that the user's computer already spent its reconnect
	// grace window without returning (either Send reported machine offline
	// after grace/startup wait, or sendable() found it offline during reconnect
	// recovery). Decide skips further local backoff retries and immediately
	// switches or stops unblamed.
	GraceExpired bool
	// CallerLost marks a lost caller lease (egress.ReasonCallerLost); another
	// owner/process took over, so the call ends immediately without retry or
	// failover.
	CallerLost bool
	// SlowTTFT is an automatic switch away from a channel whose first output
	// token exceeded the slow-TTFT threshold; it is neither retried nor blamed.
	SlowTTFT bool
	// HardTimeout is a first-frame timeout redline expiry; the channel is
	// given up without retrying and blamed unless a path failure explains it.
	HardTimeout bool
	// SendTimeout is an expiry of the send-protection budget before request
	// write completion; the channel is switched or stopped without retrying,
	// without blaming, and without skipping sibling channels unless a Path
	// failure also explains it.
	SendTimeout bool
	// NonIdempotent marks a call that may bill or cause side effects once sent
	// upstream (such as image generation). Bad requests, content filtering, and
	// ambiguous failures after Sent end immediately with no retry or failover.
	NonIdempotent bool
	// Sent reports that the request may have reached upstream (egress
	// Observation.Sent). Evaluated with NonIdempotent to prevent double billing.
	Sent bool
	// AggregatePass marks an outer failure rolled up from an aggregate pass
	// that exhausted its inner sources; source faults were already recorded on
	// the cursor.
	AggregatePass bool
}

// ChannelFault reports a failure attributable to this channel. A user
// interrupt alone is not a failure, even if the request was in flight.
func (f Failure) ChannelFault() bool {
	return !f.Infra && f.Path == "" && !f.CallerLost && !f.Local && !f.SlowTTFT && !f.SendTimeout &&
		f.Setup != ReasonFileUnsupported && f.Setup != ReasonChannelUnavailable && f.Class != FailCanceled && f.Class != FailContextOverflow &&
		(!f.Skipped || f.HardTimeout || f.FaultBeforeSkip)
}

// HealthBlame reports whether this single attempt failure faults channel
// health on a candidate of candScope called by owner, and under which
// Scope to record it. Personal channels blame their own scope on any
// ChannelFault; system channels share upstream and channel faults under
// SystemScope, isolate caller first-frame timeout redlines to
// OwnerScope(owner), and ignore caller credit exhaustion, request-content
// refusals (400 / content_filtered), and rolled-up AggregatePass failures
// (whose inner source faults were already merged onto the cursor).
func (f Failure) HealthBlame(candScope Scope, owner kernel.OwnerID) (bool, Scope) {
	if f.AggregatePass || !f.ChannelFault() {
		return false, Scope{}
	}
	if !candScope.IsSystem() {
		return true, candScope
	}
	if f.HardTimeout {
		if owner != "" {
			return true, OwnerScope(owner)
		}
		return true, SystemScope()
	}
	if f.Setup == ReasonCreditsExhausted || f.Class == FailBadRequest || f.Class == FailContentFiltered {
		return false, Scope{}
	}
	return true, SystemScope()
}

// Chain is the call's place on its channels when it failed.
type Chain struct {
	// Calls is how many calls the channel failed in a row, this one
	// included; Budget its retries (RetryBudget).
	Calls, Budget int
	// Manual: the user switches channels by hand.
	Manual bool
	// HadFailure records an unrecovered channel health fault since entering
	// this candidate; PriorBlame is the Scope that prior fault belonged to.
	HadFailure bool
	PriorBlame Scope
	// Scope is the current candidate's scope; Owner is the caller's owner id.
	Scope Scope
	Owner kernel.OwnerID
	// Next: there is a channel to move to (the one a switch names, or the
	// next from the top not spent).
	Next bool
	// Quiet: the channel is in a fast silent mode (suspect probing or cold
	// start with a healthy alternative), so retries emit no retry notice.
	Quiet bool
}

// Decision is the one answer to a failed model call.
type Decision struct {
	Verdict Verdict
	// Inline: the retry sends the call's images inline, the upstream could
	// not fetch their links.
	Inline bool
	// Quiet: the retry should not emit a user-facing retry notice (suspect
	// probe, cold start, or refusal-capped retry).
	Quiet bool
	// Budget: the effective retry budget for this retry decision.
	Budget int
	// Blame marks a channel given up on its own failure, including when
	// the user interrupts retries before the budget runs out.
	Blame bool
	// BlameScope is the health Scope to mark when Blame is true.
	BlameScope Scope
	// Path: giving the channel up gives up every channel sent from the
	// same place with it (SentFrom).
	Path   bool
	Reason FallbackReason
	Stop   StopKind
}

// Decide is the decision after a failed model call, the only place that
// judges one. Transient failures (rate limit, unavailable, interrupted) get
// the channel's full retry budget when the channel has warm prompt cache or
// no healthy alternative; a cold channel with a healthy alternative gets
// FastRetries silent retries before failing over, and a suspect channel gets
// SuspectRetries silent probe retry. Upstream refusal classes (auth, quota,
// bad_request, content_filtered) are always capped at FastRetries silent
// retries: enough to absorb a relay forwarding one upstream's balance/ban or
// a stochastic 400/filter without stalling for minutes on a deterministic
// refusal. Only a stop, a request that cannot be built, a request too long
// for the window and storage that stays down end the call, and only a key or
// client that cannot work, or a balance used up, gives the channel up at
// once. An overflow is the run's to answer by compacting its context, not
// the channel's failure: it is not retried, counted or blamed. A failed path
// (the user's computer) is retried like any failure (it may come back), then
// gives up every channel sent from it, blaming none; Next must then name a
// channel sent from elsewhere. A channel given up moves the call on by
// itself, or by hand on the user's word; otherwise the run stops on it.
func Decide(f Failure, c Chain) Decision {
	if f.Class == FailCanceled || f.Class == FailContextOverflow || f.Local || f.CallerLost {
		return Decision{Verdict: End}
	}
	if f.NonIdempotent {
		if f.Sent && f.Skipped {
			return Decision{Verdict: End}
		}
		switch f.Class {
		case FailBadRequest, FailContentFiltered:
			return Decision{Verdict: End}
		case FailAuth, FailQuota, FailRateLimited:
			// Explicitly unbilled upstream refusal: normal retry/switch applies.
		default:
			if f.Sent {
				return Decision{Verdict: End}
			}
		}
	}
	budget, quiet := c.Budget, c.Quiet
	if f.Class.refusal() && f.Path == "" && !f.Infra {
		budget = min(budget, FastRetries)
		quiet = true
	}
	timeoutReconnect := (f.HardTimeout || f.SendTimeout) && (f.ExecutorLost || f.InGrace) && !c.Manual
	if !f.Skipped && !f.GraceExpired && f.Setup == "" && !f.SlowTTFT && ((!f.HardTimeout && !f.SendTimeout) || timeoutReconnect) && c.Calls <= budget {
		return Decision{Verdict: Retry, Inline: f.LinkRefused, Quiet: quiet, Budget: budget}
	}
	if f.Infra && !f.Skipped {
		return Decision{Verdict: End}
	}
	path := f.Path != ""
	fault, scope := f.HealthBlame(c.Scope, c.Owner)
	var blame bool
	var blameScope Scope
	switch {
	case f.Skipped && c.HadFailure && c.PriorBlame.IsSystem():
		blame, blameScope = true, c.PriorBlame
	case fault:
		blame, blameScope = true, scope
	case c.HadFailure && (f.Skipped || f.ChannelFault()):
		blame, blameScope = true, c.PriorBlame
	}
	d := Decision{Verdict: Switch, Blame: blame, BlameScope: blameScope, Path: path, Reason: ReasonRetriesExhausted}
	switch {
	case f.Skipped:
		d.Reason = ReasonSkipped
	case f.Setup != "":
		d.Reason = f.Setup
	case path:
		d.Reason = f.Path
	case f.SlowTTFT:
		d.Reason = ReasonSlowTTFT
	case f.SendTimeout:
		d.Reason = ReasonSendTimeout
	case f.HardTimeout:
		d.Reason = ReasonFirstFrameTimeout
	}
	switch {
	case !c.Next:
		d.Verdict, d.Stop = Stop, StopAllChannels
	case c.Manual && !f.Skipped:
		d.Verdict, d.Stop = Stop, StopChannelFailed
	}
	return d
}

// SentFrom is the HealthKeys of the candidates sent from loc, the ones a
// failed path gives up together.
func SentFrom(cs []Candidate, loc Location) map[string]bool {
	out := map[string]bool{}
	for _, c := range cs {
		if c.Location == loc {
			out[c.HealthKey()] = true
		}
	}
	return out
}
