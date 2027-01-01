package obs

import (
	"bytes"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// NormalizeHTTPMethod bounds the HTTP method label to standard RFC 9110
// methods so untrusted custom request method tokens cannot create unbounded
// metric series.
func NormalizeHTTPMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
		http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

type intVec struct {
	name, help, kind string
	labels           []string
	series           sync.Map // formatted labels -> *atomic.Int64
}

func (v *intVec) addDelta(n int64, vals ...string) {
	k := formatLabels(v.labels, vals)
	raw, ok := v.series.Load(k)
	if !ok {
		raw, _ = v.series.LoadOrStore(k, new(atomic.Int64))
	}
	raw.(*atomic.Int64).Add(n)
}

func (v *intVec) write(b *bytes.Buffer) {
	type row struct {
		labels string
		val    int64
	}
	var rows []row
	v.series.Range(func(k, val any) bool {
		rows = append(rows, row{labels: k.(string), val: val.(*atomic.Int64).Load()})
		return true
	})
	if len(rows) == 0 {
		return
	}
	slices.SortFunc(rows, func(a, b row) int { return strings.Compare(a.labels, b.labels) })
	writeHeader(b, v.name, v.help, v.kind)
	for _, r := range rows {
		writeIntSample(b, v.name, r.labels, r.val)
	}
}

type counterVec struct{ intVec }

func newCounterVec(name, help string, labels ...string) counterVec {
	return counterVec{intVec{name: name, help: help, kind: "counter", labels: labels}}
}

func (c *counterVec) add(n int64, vals ...string) {
	if n > 0 {
		c.addDelta(n, vals...)
	}
}

// CounterVec is a labeled monotonic counter registered on a Metrics registry.
// Every method is safe on a nil receiver.
type CounterVec struct {
	v counterVec
}

// Add increments the counter series for labelValues by n when n > 0.
func (c *CounterVec) Add(n int64, labelValues ...string) {
	if c != nil {
		c.v.add(n, labelValues...)
	}
}

// Init ensures the counter series for labelValues exists starting at zero so
// Prometheus increase/rate calculations observe the first 0 -> 1 transition.
func (c *CounterVec) Init(labelValues ...string) {
	if c != nil {
		c.v.addDelta(0, labelValues...)
	}
}

type gaugeVec struct{ intVec }

func newGaugeVec(name, help string, labels ...string) gaugeVec {
	return gaugeVec{intVec{name: name, help: help, kind: "gauge", labels: labels}}
}

func (g *gaugeVec) add(n int64, vals ...string) { g.addDelta(n, vals...) }

type histogramVec struct {
	name, help string
	labels     []string
	bounds     []float64
	boundStrs  []string
	series     sync.Map // formatted labels -> *histogramSeries
}

type histogramSeries struct {
	// buckets[0..len(bounds)-1] hold per-bucket counts and buckets[len(bounds)]
	// holds overflow (> bounds[last]). Summing on read preserves monotonicity
	// and keeps +Inf equal to _count under concurrent Observe calls.
	buckets []atomic.Uint64
	sumBits atomic.Uint64
}

func newHistogramVec(name, help string, bounds []float64, labels ...string) histogramVec {
	bs := make([]string, len(bounds))
	for i, v := range bounds {
		bs[i] = strconv.FormatFloat(v, 'g', -1, 64)
	}
	return histogramVec{name: name, help: help, labels: labels, bounds: bounds, boundStrs: bs}
}

func (h *histogramVec) getSeries(vals ...string) *histogramSeries {
	k := formatLabels(h.labels, vals)
	raw, ok := h.series.Load(k)
	if !ok {
		raw, _ = h.series.LoadOrStore(k, &histogramSeries{buckets: make([]atomic.Uint64, len(h.bounds)+1)})
	}
	return raw.(*histogramSeries)
}

func (h *histogramVec) init(vals ...string) {
	h.getSeries(vals...)
}

func (h *histogramVec) observe(v float64, vals ...string) {
	if math.IsNaN(v) {
		return
	}
	v = max(v, 0)
	s := h.getSeries(vals...)
	idx := 0
	for idx < len(h.bounds) && v > h.bounds[idx] {
		idx++
	}
	s.buckets[idx].Add(1)
	addFloat64(&s.sumBits, v)
}

func (h *histogramVec) write(b *bytes.Buffer) {
	type row struct {
		labels string
		series *histogramSeries
	}
	var rows []row
	h.series.Range(func(k, v any) bool {
		rows = append(rows, row{labels: k.(string), series: v.(*histogramSeries)})
		return true
	})
	if len(rows) == 0 {
		return
	}
	slices.SortFunc(rows, func(a, b row) int { return strings.Compare(a.labels, b.labels) })
	writeHeader(b, h.name, h.help, "histogram")
	bucketName, sumName, countName := h.name+"_bucket", h.name+"_sum", h.name+"_count"
	for _, r := range rows {
		sum := math.Float64frombits(r.series.sumBits.Load())
		var cum uint64
		for i, le := range h.boundStrs {
			cum += r.series.buckets[i].Load()
			writeBucketSample(b, bucketName, r.labels, le, cum)
		}
		cum += r.series.buckets[len(h.bounds)].Load()
		writeBucketSample(b, bucketName, r.labels, "+Inf", cum)
		writeFloatSample(b, sumName, r.labels, sum)
		writeUintSample(b, countName, r.labels, cum)
	}
}

func addFloat64(bits *atomic.Uint64, delta float64) {
	for {
		old := bits.Load()
		next := math.Float64bits(math.Float64frombits(old) + delta)
		if bits.CompareAndSwap(old, next) {
			return
		}
	}
}
