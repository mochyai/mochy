package obs

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const prometheusContentType = "text/plain; version=0.0.4; charset=utf-8"

// Config configures a Metrics registry. All callback fields are optional;
// omitting a callback simply omits its pull-time metric family.
type Config struct {
	Version           string
	Form              string
	Engine            string
	Now               func() time.Time
	Process           func() ProcessState
	Pools             func() []PoolStat
	ConnectedMachines func() int
}

// Metrics records process-wide counters, gauges, and histograms and exposes
// them in Prometheus 0.0.4 text format. Every method is safe on a nil receiver.
type Metrics struct {
	version           string
	form              string
	engine            string
	now               func() time.Time
	startedAt         time.Time
	process           func() ProcessState
	pools             func() []PoolStat
	connectedMachines func() int

	httpInflight     gaugeVec
	httpRequests     counterVec
	httpDuration     histogramVec
	httpPanics       counterVec
	httpStreamAborts counterVec

	storeOps            counterVec
	storeDuration       histogramVec
	storeTxRedos        atomic.Int64
	storeLivenessEvents counterVec

	workSchedulerRunning   atomic.Bool
	workSchedulerRounds    counterVec
	workSchedulerLastRound atomic.Int64
	workEnqueued           counterVec
	workClaims             counterVec
	workClaimWait          histogramVec
	workInflight           gaugeVec
	workAttempts           counterVec
	workDuration           histogramVec
	workEndCommits         counterVec

	runsTotal      counterVec
	runDuration    histogramVec
	runFirstOutput histogramVec

	modelInflight gaugeVec
	modelTTFT     histogramVec
	modelAttempts counterVec
	modelDuration histogramVec
	modelFailover counterVec
	modelTokens   counterVec

	sandboxDuration histogramVec

	traceExported counterVec
	traceDropped  atomic.Int64

	extMu       sync.RWMutex
	extCounters []*CounterVec
}

var (
	httpDurationBuckets    = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	storeDurationBuckets   = []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	workClaimWaitBuckets   = []float64{0.005, 0.025, 0.1, 0.5, 1, 5, 15, 60, 300}
	workDurationBuckets    = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 15, 30, 60, 300}
	runDurationBuckets     = []float64{0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900}
	runFirstOutputBuckets  = []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 45, 90}
	modelTTFTBuckets       = []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 45, 90}
	modelDurationBuckets   = []float64{0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	sandboxDurationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 45, 90}
)

// NewMetrics constructs a Metrics registry. When cfg.Now is non-nil it records
// the start time used to compute mochy_process_uptime_seconds.
func NewMetrics(cfg Config) *Metrics {
	m := &Metrics{
		version:           cfg.Version,
		form:              cfg.Form,
		engine:            cfg.Engine,
		now:               cfg.Now,
		process:           cfg.Process,
		pools:             cfg.Pools,
		connectedMachines: cfg.ConnectedMachines,

		httpInflight:     newGaugeVec("mochy_http_inflight_requests", "Current number of in-flight HTTP requests.", "kind"),
		httpRequests:     newCounterVec("mochy_http_requests_total", "Total number of completed HTTP requests.", "method", "route", "status"),
		httpDuration:     newHistogramVec("mochy_http_request_duration_seconds", "Non-streaming HTTP request duration in seconds.", httpDurationBuckets, "method", "route"),
		httpPanics:       newCounterVec("mochy_http_panics_total", "Total number of recovered panics in HTTP handlers.", "route"),
		httpStreamAborts: newCounterVec("mochy_http_stream_aborts_total", "Total number of aborted HTTP streams.", "route"),

		storeOps:            newCounterVec("mochy_store_ops_total", "Total number of store operations.", "op", "outcome"),
		storeDuration:       newHistogramVec("mochy_store_op_duration_seconds", "Store operation duration in seconds.", storeDurationBuckets, "op"),
		storeLivenessEvents: newCounterVec("mochy_store_liveness_events_total", "Total number of store liveness state transitions.", "event"),

		workSchedulerRounds: newCounterVec("mochy_work_scheduler_rounds_total", "Total number of work scheduler rounds by outcome.", "outcome"),
		workEnqueued:        newCounterVec("mochy_work_enqueued_total", "Total number of work items enqueued.", "kind"),
		workClaims:          newCounterVec("mochy_work_claims_total", "Total number of claimed work items.", "kind", "mode"),
		workClaimWait:       newHistogramVec("mochy_work_claim_wait_seconds", "Time a work item waited before being claimed in seconds.", workClaimWaitBuckets, "kind"),
		workInflight:        newGaugeVec("mochy_work_inflight_attempts", "Current number of in-flight work attempts.", "kind"),
		workAttempts:        newCounterVec("mochy_work_attempts_total", "Total number of completed work attempts.", "kind", "outcome"),
		workDuration:        newHistogramVec("mochy_work_attempt_duration_seconds", "Work attempt duration in seconds.", workDurationBuckets, "kind", "outcome"),
		workEndCommits:      newCounterVec("mochy_work_end_commits_total", "Total number of work item completion commits.", "kind", "outcome"),

		runsTotal:      newCounterVec("mochy_runs_total", "Total number of completed runs.", "kind", "outcome"),
		runDuration:    newHistogramVec("mochy_run_duration_seconds", "Run duration in seconds.", runDurationBuckets, "kind", "outcome"),
		runFirstOutput: newHistogramVec("mochy_run_first_output_seconds", "Time to first output for a run in seconds.", runFirstOutputBuckets, "kind"),

		modelInflight: newGaugeVec("mochy_model_inflight_attempts", "Current number of in-flight model attempts.", "format", "location"),
		modelTTFT:     newHistogramVec("mochy_model_ttft_seconds", "Time to first token for streaming model calls in seconds.", modelTTFTBuckets, "format", "location"),
		modelAttempts: newCounterVec("mochy_model_attempts_total", "Total number of completed model attempts.", "format", "location", "mode", "outcome", "failure_class"),
		modelDuration: newHistogramVec("mochy_model_attempt_duration_seconds", "Model attempt duration in seconds.", modelDurationBuckets, "format", "location", "mode", "outcome"),
		modelFailover: newCounterVec("mochy_model_failovers_total", "Total number of model failover decisions.", "action", "reason"),
		modelTokens:   newCounterVec("mochy_model_tokens_total", "Total number of model tokens accounted by direction.", "format", "direction"),

		sandboxDuration: newHistogramVec("mochy_sandbox_op_duration_seconds", "Sandbox lifecycle operation duration in seconds.", sandboxDurationBuckets, "provider", "op", "outcome"),

		traceExported: newCounterVec("mochy_trace_spans_exported_total", "Total number of trace spans exported by outcome.", "outcome"),
	}
	if cfg.Now != nil {
		m.startedAt = cfg.Now()
	}
	return m
}

func (m *Metrics) writeTo(buf *bytes.Buffer) {
	m.writePullMetrics(buf)

	m.httpInflight.write(buf)
	m.httpRequests.write(buf)
	m.httpDuration.write(buf)
	m.httpPanics.write(buf)
	m.httpStreamAborts.write(buf)

	m.storeOps.write(buf)
	m.storeDuration.write(buf)
	writeHeader(buf, "mochy_store_tx_redos_total", "Total number of store transaction retries after write conflicts.", "counter")
	writeIntSample(buf, "mochy_store_tx_redos_total", "", m.storeTxRedos.Load())
	m.storeLivenessEvents.write(buf)

	writeHeader(buf, "mochy_work_scheduler_running", "Whether the work scheduler loop is running (1=running, 0=stopped).", "gauge")
	writeIntSample(buf, "mochy_work_scheduler_running", "", boolToInt64(m.workSchedulerRunning.Load()))
	m.workSchedulerRounds.write(buf)
	writeHeader(buf, "mochy_work_scheduler_last_round_timestamp_seconds", "Unix timestamp of the last non-error work scheduler round.", "gauge")
	writeIntSample(buf, "mochy_work_scheduler_last_round_timestamp_seconds", "", m.workSchedulerLastRound.Load())
	m.workEnqueued.write(buf)
	m.workClaims.write(buf)
	m.workClaimWait.write(buf)
	m.workInflight.write(buf)
	m.workAttempts.write(buf)
	m.workDuration.write(buf)
	m.workEndCommits.write(buf)

	m.runsTotal.write(buf)
	m.runDuration.write(buf)
	m.runFirstOutput.write(buf)

	m.modelInflight.write(buf)
	m.modelTTFT.write(buf)
	m.modelAttempts.write(buf)
	m.modelDuration.write(buf)
	m.modelFailover.write(buf)
	m.modelTokens.write(buf)

	m.sandboxDuration.write(buf)

	m.traceExported.write(buf)
	writeHeader(buf, "mochy_trace_spans_dropped_total", "Total number of trace spans dropped before export.", "counter")
	writeIntSample(buf, "mochy_trace_spans_dropped_total", "", m.traceDropped.Load())

	m.extMu.RLock()
	ext := slices.Clone(m.extCounters)
	m.extMu.RUnlock()
	for _, c := range ext {
		c.v.write(buf)
	}
}

// RegisterCounterVec registers and returns an additional labeled counter family
// written alongside built-in metrics. Safe on a nil receiver.
func (m *Metrics) RegisterCounterVec(name, help string, labels ...string) *CounterVec {
	if m == nil {
		return nil
	}
	c := &CounterVec{v: newCounterVec(name, help, slices.Clone(labels)...)}
	m.extMu.Lock()
	m.extCounters = append(m.extCounters, c)
	m.extMu.Unlock()
	return c
}

// WritePrometheus writes all metrics in Prometheus 0.0.4 text exposition format.
func (m *Metrics) WritePrometheus(w io.Writer) {
	if m == nil || w == nil {
		return
	}
	if buf, ok := w.(*bytes.Buffer); ok {
		m.writeTo(buf)
		return
	}
	var buf bytes.Buffer
	m.writeTo(&buf)
	if _, err := w.Write(buf.Bytes()); err != nil {
		return
	}
}

// Handler returns an HTTP handler serving Prometheus metrics on GET and HEAD.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var buf bytes.Buffer
		if m != nil {
			m.writeTo(&buf)
		}
		w.Header().Set("Content-Type", prometheusContentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		if _, err := w.Write(buf.Bytes()); err != nil {
			return
		}
	})
}
