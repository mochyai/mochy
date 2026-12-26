package control

import (
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
)

const (
	systemHealthCapacity    = 64
	systemHealthWindow      = time.Hour
	systemHealthBucketCount = 24
	systemHealthBucketSecs  = 3600
)

// OfficialModelHealthBucket summarizes deployment-channel call outcomes within
// one hourly bucket inside the past-24h history strip.
type OfficialModelHealthBucket struct {
	Status    string
	Total     int64
	Succeeded int64
	Failed    int64
}

// OfficialModelHealth summarizes recent deployment-channel call outcomes for
// one catalog model within the rolling health window and past-24h buckets.
type OfficialModelHealth struct {
	Status       string
	Total        int64
	Succeeded    int64
	Failed       int64
	MedianTTFTMs *int64
	Buckets      []OfficialModelHealthBucket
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

type healthSlot struct {
	epoch     int64
	total     int64
	succeeded int64
	failed    int64
}

type healthRing struct {
	buf   [systemHealthCapacity]healthSample
	next  int
	count int
	slots [systemHealthBucketCount]healthSlot
}

func healthHourEpoch(t time.Time) int64 {
	sec := t.UTC().Unix()
	q := sec / systemHealthBucketSecs
	if sec < 0 && sec%systemHealthBucketSecs != 0 {
		q--
	}
	return q
}

func healthSlotIndex(epoch int64) int {
	return int(((epoch % systemHealthBucketCount) + systemHealthBucketCount) % systemHealthBucketCount)
}

func classifyBucketStatus(total, succeeded, failed int64) string {
	if total == 0 {
		return "idle"
	}
	rate := float64(succeeded) / float64(total)
	if (total >= 2 && succeeded == 0) || (total >= 4 && rate < 0.5) {
		return "unavailable"
	}
	if failed > 0 && rate < 0.95 {
		return "degraded"
	}
	return "healthy"
}

func (r *healthRing) push(s healthSample) {
	r.buf[r.next] = s
	r.next = (r.next + 1) % systemHealthCapacity
	if r.count < systemHealthCapacity {
		r.count++
	}
	if s.at.IsZero() {
		return
	}
	ep := healthHourEpoch(s.at)
	idx := healthSlotIndex(ep)
	slot := &r.slots[idx]
	if slot.total == 0 || ep > slot.epoch {
		*slot = healthSlot{epoch: ep}
	}
	if slot.epoch != ep {
		return
	}
	slot.total++
	if s.succeeded {
		slot.succeeded++
	} else {
		slot.failed++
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
		slots    [systemHealthBucketCount]healthSlot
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
	slots = ring.slots
	h.mu.RUnlock()

	nowEp := healthHourEpoch(now)
	var buckets []OfficialModelHealthBucket
	hasAnyBucket := false
	for i := 0; i < systemHealthBucketCount; i++ {
		ep := nowEp - int64(systemHealthBucketCount-1-i)
		sl := slots[healthSlotIndex(ep)]
		if sl.epoch == ep && sl.total > 0 {
			hasAnyBucket = true
			break
		}
	}
	if hasAnyBucket {
		buckets = make([]OfficialModelHealthBucket, systemHealthBucketCount)
		for i := 0; i < systemHealthBucketCount; i++ {
			ep := nowEp - int64(systemHealthBucketCount-1-i)
			sl := slots[healthSlotIndex(ep)]
			if sl.epoch != ep || sl.total == 0 {
				buckets[i] = OfficialModelHealthBucket{Status: "idle"}
				continue
			}
			buckets[i] = OfficialModelHealthBucket{
				Status:    classifyBucketStatus(sl.total, sl.succeeded, sl.failed),
				Total:     sl.total,
				Succeeded: sl.succeeded,
				Failed:    sl.failed,
			}
		}
	}

	if total == 0 {
		return OfficialModelHealth{Status: "idle", Buckets: buckets}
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
		Buckets:      buckets,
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
func IsUpstreamHealthFailure(f domain.Failure) bool {
	if f.Skipped || f.Infra || f.Local || f.CallerLost || f.Path != "" || f.SlowTTFT || f.SendTimeout {
		return false
	}
	if f.Setup == domain.ReasonCreditsExhausted || f.Setup == domain.ReasonFileUnsupported || f.Setup == domain.ReasonChannelUnavailable {
		return false
	}
	switch f.Class {
	case domain.FailUnavailable, domain.FailRateLimited, domain.FailAuth, domain.FailQuota:
		return true
	default:
		return false
	}
}
