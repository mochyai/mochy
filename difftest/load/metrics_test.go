package load

import (
	"strings"
	"testing"
	"time"

	"github.com/mochyai/difftest/fakeup"
)

func TestMetricsOf(t *testing.T) {
	ms := time.Millisecond
	raw := Raw{
		Results: []Result{
			{Conv: 0, Index: 0, Latency: 400 * ms, FirstFrame: 10 * ms},
			{Conv: 0, Index: 1, Latency: 700 * ms, FirstFrame: 30 * ms, Tool: true},
			{Conv: 1, Index: 0, Err: "http_500"},
			{Conv: 1, Index: 1, Err: "skipped"},
		},
		Model:  map[[2]int]time.Duration{{0, 0}: 300 * ms, {0, 1}: 500 * ms, {1, 0}: 300 * ms},
		Delays: []time.Duration{20 * ms, 40 * ms}, Missing: 1, Wall: 2 * time.Second,
		DB:  DBStats{Commits: 50, Inserted: 10, Updated: 20, Deleted: 2, Blocks: 1000},
		CPU: 500 * ms, Life: Usage{CPU: 2 * time.Second, PeakRSS: 64 << 20},
	}
	m := MetricsOf(raw)
	checks := []struct {
		name      string
		got, want float64
	}{
		{"turns", float64(m.Turns), 4},
		{"ok", float64(m.OK), 2},
		{"latency p50 minus model time", m.LatencyP50, 100},
		{"latency p99 minus model time", m.LatencyP99, 200},
		{"first frame p95", m.FirstP95, 30},
		{"throughput counts finished turns", m.Throughput, 1},
		{"list p50", m.ListP50, 20},
		{"list max", m.ListMax, 40},
		{"missed", float64(m.ListMissed), 1},
		{"commits per finished turn", m.Commits, 25},
		{"blocks per finished turn", m.Blocks, 500},
		{"cpu", m.CPU, 0.5},
		{"rss MiB", m.PeakRSS, 64},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	if m.Errors["http_500"] != 1 || m.Errors["skipped"] != 1 || len(m.Errors) != 2 {
		t.Errorf("errors %v, want http_500 and skipped once", m.Errors)
	}
}

func TestMetricsOfNoTurns(t *testing.T) {
	m := MetricsOf(Raw{})
	if m.Throughput != 0 || m.Commits != 0 || m.LatencyP50 != 0 {
		t.Fatalf("empty run gave %+v", m)
	}
}

func TestLevelAndMarkdown(t *testing.T) {
	l := Level{System: "new", Conversations: 8, Runs: []Metrics{
		{OK: 10, LatencyP50: 30, CPU: 1, Errors: map[string]int{"RUN_ERROR:x": 1}},
		{OK: 10, LatencyP50: 10, CPU: 2, Errors: map[string]int{}, ListMissed: 2},
		{OK: 10, LatencyP50: 20, CPU: 3, Errors: map[string]int{"RUN_ERROR:x": 2}},
	}}
	l.Summarise()
	if got := l.Summary["latency_p50_ms"]; got != (Spread{20, 10, 30}) {
		t.Fatalf("latency spread %+v", got)
	}
	if got := l.Summary["cpu_ms_per_turn"]; got != (Spread{200, 100, 300}) {
		t.Fatalf("cpu per turn spread %+v", got)
	}
	if l.Errors["RUN_ERROR:x"] != 3 {
		t.Fatalf("errors %v, want RUN_ERROR:x summed to 3", l.Errors)
	}
	md := Report{NewTree: "abc", Levels: []Level{l}, Failures: []string{"new_c1_r0: boom"}}.Markdown()
	for _, want := range []string{"| new | 8 | 20 [10–30] |", "RUN_ERROR:x×3 | 2 | 0 |", "server tree abc,", "FAILED: new_c1_r0: boom"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
}

// A run fails on an errored or unsent turn, a turn the list never showed
// settled, or a model call count off the plan; a clean run has none.
func TestProblems(t *testing.T) {
	clean := Metrics{Turns: 10, OK: 10, Errors: map[string]int{}, Expected: 12, Called: 12}
	if p := clean.Problems(); len(p) != 0 {
		t.Fatalf("clean run: %q", p)
	}
	tests := []struct {
		name  string
		plant func(*Metrics)
		want  string
	}{
		{"errored turn", func(m *Metrics) { m.OK, m.Errors = 9, map[string]int{"http_202": 1} }, "1 of 10 turns failed: http_202×1"},
		{"unsent turn", func(m *Metrics) { m.OK, m.Errors = 9, map[string]int{"skipped": 1} }, "skipped×1"},
		{"missed list", func(m *Metrics) { m.ListMissed = 2 }, "2 finished turns never showed settled"},
		{"extra call", func(m *Metrics) { m.Called = 13 }, "13 model calls, the plan has 12"},
		{"missing call", func(m *Metrics) { m.Called = 11 }, "11 model calls, the plan has 12"},
		{"unsettled wire", func(m *Metrics) { m.Unsettled = true }, "never went quiet"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := clean
			m.Errors = map[string]int{}
			tt.plant(&m)
			p := m.Problems()
			if len(p) != 1 || !strings.Contains(p[0], tt.want) {
				t.Fatalf("problems %q, want one containing %q", p, tt.want)
			}
		})
	}
}

// The upstream's real model time splits a turn's latency into the timer's
// overshoot and the server's own part.
func TestPacingSplitsLatency(t *testing.T) {
	ms := time.Millisecond
	t0 := time.Now()
	req := func(took time.Duration) fakeup.Request {
		return fakeup.Request{Lane: "c0", Received: t0, Sent: []time.Time{t0.Add(took / 2), t0.Add(took)}}
	}
	text := fakeup.Reply{Text: "ab", Chunks: 2, Delay: 100 * ms, Interval: 50 * ms} // paced 150ms
	conv := []Turn{
		{Conv: 0, Index: 0, Lane: "c0", Replies: []fakeup.Reply{text}},
		{Conv: 0, Index: 1, Lane: "c0", Replies: []fakeup.Reply{text, text}},
	}
	actual := map[[2]int]time.Duration{}
	actualModel(conv, map[string][]fakeup.Request{"c0": {req(160 * ms), req(170 * ms), req(180 * ms)}}, actual)
	if actual[[2]int{0, 0}] != 160*ms || actual[[2]int{0, 1}] != 350*ms {
		t.Fatalf("actual %v", actual)
	}
	short := map[[2]int]time.Duration{}
	actualModel(conv, map[string][]fakeup.Request{"c0": {req(160 * ms)}}, short)
	if len(short) != 0 {
		t.Fatalf("a lane off the plan was split by turn: %v", short)
	}
	raw := Raw{
		Results: []Result{{Conv: 0, Index: 0, Latency: 200 * ms}, {Conv: 0, Index: 1, Latency: 400 * ms}},
		Model:   map[[2]int]time.Duration{{0, 0}: 150 * ms, {0, 1}: 300 * ms},
		Actual:  actual,
	}
	m := MetricsOf(raw)
	if m.PaceOverP50 != 10 || m.PaceOverP95 != 50 || m.NetP50 != 40 || m.NetP99 != 50 {
		t.Fatalf("pace over p50 %v p95 %v, net p50 %v p99 %v", m.PaceOverP50, m.PaceOverP95, m.NetP50, m.NetP99)
	}
}
