package obs

import (
	"strconv"
	"time"
)

func (m *Metrics) HTTPInflightInc(kind string) {
	if m != nil {
		m.httpInflight.add(1, kind)
	}
}

func (m *Metrics) HTTPInflightDec(kind string) {
	if m != nil {
		m.httpInflight.add(-1, kind)
	}
}

func (m *Metrics) ObserveHTTPRequest(method, route string, status int, dur time.Duration, stream bool) {
	if m == nil {
		return
	}
	method = NormalizeHTTPMethod(method)
	m.httpRequests.add(1, method, route, strconv.Itoa(status))
	if !stream {
		m.httpDuration.observe(dur.Seconds(), method, route)
	}
}

func (m *Metrics) IncHTTPPanic(route string) {
	if m != nil {
		m.httpPanics.add(1, route)
	}
}

func (m *Metrics) IncHTTPStreamAbort(route string) {
	if m != nil {
		m.httpStreamAborts.add(1, route)
	}
}

func (m *Metrics) ObserveStoreOp(op, outcome string, dur time.Duration) {
	if m == nil {
		return
	}
	m.storeOps.add(1, op, outcome)
	m.storeDuration.observe(dur.Seconds(), op)
}

func (m *Metrics) IncStoreTxRedo() {
	if m != nil {
		m.storeTxRedos.Add(1)
	}
}

func (m *Metrics) IncStoreLivenessEvent(event string) {
	if m != nil {
		m.storeLivenessEvents.add(1, event)
	}
}

func (m *Metrics) SetWorkSchedulerRunning(running bool) {
	if m != nil {
		m.workSchedulerRunning.Store(running)
	}
}

func (m *Metrics) ObserveWorkSchedulerRound(outcome string, at time.Time) {
	if m == nil {
		return
	}
	m.workSchedulerRounds.add(1, outcome)
	if outcome != "error" && !at.IsZero() {
		m.workSchedulerLastRound.Store(at.Unix())
	}
}

func (m *Metrics) IncWorkEnqueued(kind string) {
	if m != nil {
		m.workEnqueued.add(1, kind)
	}
}

func (m *Metrics) IncWorkClaim(kind, mode string) {
	if m != nil {
		m.workClaims.add(1, kind, mode)
	}
}

func (m *Metrics) ObserveWorkClaimWait(kind string, wait time.Duration) {
	if m != nil {
		m.workClaimWait.observe(wait.Seconds(), kind)
	}
}

func (m *Metrics) WorkInflightInc(kind string) {
	if m != nil {
		m.workInflight.add(1, kind)
	}
}

func (m *Metrics) WorkInflightDec(kind string) {
	if m != nil {
		m.workInflight.add(-1, kind)
	}
}

func (m *Metrics) ObserveWorkAttempt(kind, outcome string, dur time.Duration) {
	if m == nil {
		return
	}
	m.workAttempts.add(1, kind, outcome)
	m.workDuration.observe(dur.Seconds(), kind, outcome)
}

func (m *Metrics) IncWorkEndCommit(kind, outcome string) {
	if m != nil {
		m.workEndCommits.add(1, kind, outcome)
	}
}

func (m *Metrics) ObserveRunEnd(kind, outcome string, dur time.Duration) {
	if m == nil {
		return
	}
	m.runsTotal.add(1, kind, outcome)
	m.runDuration.observe(dur.Seconds(), kind, outcome)
}

func (m *Metrics) ObserveRunFirstOutput(kind string, dur time.Duration) {
	if m != nil {
		m.runFirstOutput.observe(dur.Seconds(), kind)
	}
}

func (m *Metrics) ModelInflightInc(format, location string) {
	if m != nil {
		m.modelInflight.add(1, format, location)
	}
}

func (m *Metrics) ModelInflightDec(format, location string) {
	if m != nil {
		m.modelInflight.add(-1, format, location)
	}
}

func (m *Metrics) ObserveModelTTFT(format, location string, dur time.Duration) {
	if m != nil {
		m.modelTTFT.observe(dur.Seconds(), format, location)
	}
}

func (m *Metrics) ObserveModelAttempt(format, location, mode, outcome, failureClass string, dur time.Duration) {
	if m == nil {
		return
	}
	m.modelAttempts.add(1, format, location, mode, outcome, failureClass)
	m.modelDuration.observe(dur.Seconds(), format, location, mode, outcome)
}

func (m *Metrics) IncModelFailover(action, reason string) {
	if m != nil {
		m.modelFailover.add(1, action, reason)
	}
}

func (m *Metrics) AddModelTokens(format string, input, output, reasoning, cacheRead int64) {
	if m == nil {
		return
	}
	m.modelTokens.add(input, format, "input")
	m.modelTokens.add(output, format, "output")
	m.modelTokens.add(reasoning, format, "reasoning")
	m.modelTokens.add(cacheRead, format, "cache_read")
}

func (m *Metrics) IncTraceSpansExported(outcome string, n int64) {
	if m != nil {
		m.traceExported.add(n, outcome)
	}
}

func (m *Metrics) IncTraceSpansDropped(n int64) {
	if m != nil && n > 0 {
		m.traceDropped.Add(n)
	}
}

func (m *Metrics) InitSandboxOp(provider, op, outcome string) {
	if m == nil || provider == "" || op == "" || outcome == "" {
		return
	}
	m.sandboxDuration.init(provider, op, outcome)
}

func (m *Metrics) ObserveSandboxOp(provider, op, outcome string, dur time.Duration) {
	if m == nil || provider == "" || op == "" {
		return
	}
	m.sandboxDuration.observe(dur.Seconds(), provider, op, outcome)
}
