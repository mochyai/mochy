package app

import (
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
)

const (
	systemHealthCapacity = 64
	systemHealthWindow   = time.Hour
)

// OfficialModelHealth summarizes recent deployment-channel call outcomes for
// one catalog model within the rolling health window.
type OfficialModelHealth struct {
	Status       string
	Total        int64
	Succeeded    int64
	Failed       int64
	MedianTTFTMs *int64
}

type healthKey struct {
	channel string
	model   string
}

type healthSample struct {
	at        time.Time
	succeeded bool
	ttftMs    int64
	hasTTFT   bool
}

type healthRing struct {
	buf   [systemHealthCapacity]healthSample
	next  int
	count int
}

func (r *healthRing) push(s healthSample) {
	r.buf[r.next] = s
	r.next = (r.next + 1) % systemHealthCapacity
	if r.count < systemHealthCapacity {
		r.count++
	}
}

// systemHealth is a process-local, bounded in-memory ring buffer tracking
// recent deployment-channel call outcomes as best-effort advisory telemetry.
// In multi-instance deployments, each instance reports its own recent traffic
// and starts idle on restart, avoiding database write amplification.
type systemHealth struct {
	mu    sync.RWMutex
	rings map[healthKey]*healthRing
}

func newSystemHealth() *systemHealth {
	return &systemHealth{rings: map[healthKey]*healthRing{}}
}

func (h *systemHealth) record(channelKey, modelKey string, sample healthSample) {
	if h == nil || channelKey == "" || modelKey == "" {
		return
	}
	key := healthKey{channel: channelKey, model: modelKey}
	h.mu.Lock()
	ring := h.rings[key]
	if ring == nil {
		ring = &healthRing{}
		h.rings[key] = ring
	}
	ring.push(sample)
	h.mu.Unlock()
}

// Snapshot computes the rolling health summary for (channelKey, modelKey) over
// samples within the last hour relative to now.
func (h *systemHealth) Snapshot(channelKey, modelKey string, now time.Time) OfficialModelHealth {
	if h == nil || channelKey == "" || modelKey == "" {
		return OfficialModelHealth{Status: "idle"}
	}
	cutoff := now.Add(-systemHealthWindow)
	h.mu.RLock()
	ring := h.rings[healthKey{channel: channelKey, model: modelKey}]
	if ring == nil || ring.count == 0 {
		h.mu.RUnlock()
		return OfficialModelHealth{Status: "idle"}
	}
	var (
		outcomes [systemHealthCapacity]bool
		nOut     int
		ttfts    [systemHealthCapacity]int64
		nTTFT    int
		total    int64
		okCount  int64
		failCnt  int64
	)
	start := (ring.next - ring.count + systemHealthCapacity) % systemHealthCapacity
	for i := 0; i < ring.count; i++ {
		s := ring.buf[(start+i)%systemHealthCapacity]
		if s.at.Before(cutoff) {
			continue
		}
		total++
		outcomes[nOut] = s.succeeded
		nOut++
		if s.succeeded {
			okCount++
		} else {
			failCnt++
		}
		if s.hasTTFT {
			ttfts[nTTFT] = s.ttftMs
			nTTFT++
		}
	}
	h.mu.RUnlock()

	if total == 0 {
		return OfficialModelHealth{Status: "idle"}
	}

	lastSucceeded := outcomes[nOut-1]
	tail := min(3, nOut)
	allTailFailed := true
	for i := nOut - tail; i < nOut; i++ {
		if outcomes[i] {
			allTailFailed = false
			break
		}
	}
	rate := float64(okCount) / float64(total)
	status := "healthy"
	switch {
	case (total >= 2 && allTailFailed) || (total >= 4 && rate < 0.5):
		status = "unavailable"
	case failCnt > 0 && (rate < 0.95 || !lastSucceeded):
		status = "degraded"
	}

	var median *int64
	if nTTFT > 0 {
		vals := ttfts[:nTTFT]
		slices.Sort(vals)
		var med int64
		if nTTFT%2 == 1 {
			med = vals[nTTFT/2]
		} else {
			lo, hi := vals[nTTFT/2-1], vals[nTTFT/2]
			med = lo + (hi-lo)/2
		}
		median = &med
	}

	return OfficialModelHealth{
		Status:       status,
		Total:        total,
		Succeeded:    okCount,
		Failed:       failCnt,
		MedianTTFTMs: median,
	}
}

// RecordSuccess records a completed deployment-channel model call. Calls on
// non-deployment channels are ignored.
func (s *SystemChannels) RecordSuccess(ch domain.ChannelID, modelKey string, now time.Time, ttftMs *int64) {
	if s == nil || s.health == nil || modelKey == "" || s.entry(ch) == nil {
		return
	}
	sample := healthSample{at: now, succeeded: true}
	if ttftMs != nil {
		sample.ttftMs = max(*ttftMs, 0)
		sample.hasTTFT = true
	}
	s.health.record(string(ch), modelKey, sample)
}

// RecordFailure records an upstream failure on a deployment-channel model.
// Calls on non-deployment channels are ignored.
func (s *SystemChannels) RecordFailure(ch domain.ChannelID, modelKey string, now time.Time) {
	if s == nil || s.health == nil || modelKey == "" || s.entry(ch) == nil {
		return
	}
	s.health.record(string(ch), modelKey, healthSample{at: now, succeeded: false})
}

// isUpstreamHealthFailure reports whether f is an upstream failure class that
// reflects deployment-channel availability rather than caller cancellation,
// client-side errors, local storage faults, or owner credit exhaustion.
func isUpstreamHealthFailure(f domain.Failure) bool {
	if f.Skipped || f.Infra || f.Local || f.CallerLost || f.Path != "" || f.SlowTTFT || f.SendTimeout {
		return false
	}
	if f.Setup == domain.ReasonCreditsExhausted || f.Setup == domain.ReasonFileUnsupported {
		return false
	}
	switch f.Class {
	case domain.FailUnavailable, domain.FailRateLimited, domain.FailAuth, domain.FailQuota:
		return true
	default:
		return false
	}
}
