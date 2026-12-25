package load

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Report is the whole result written to .cache/load.
type Report struct {
	Started  string         `json:"started"`
	NewTree  string         `json:"new_tree"`
	Workload map[string]any `json:"workload"`
	Levels   []Level        `json:"levels"`
	Failures []string       `json:"failures,omitempty"` // runs that did not complete or had Problems
}

// column is one table column: a summarised number and its format.
type column struct{ head, key, format string }

var (
	clientCols = []column{
		{"lat p50", "latency_p50_ms", "%.0f"}, {"lat p95", "latency_p95_ms", "%.0f"}, {"lat p99", "latency_p99_ms", "%.0f"},
		{"1st frame p50", "first_frame_p50_ms", "%.0f"}, {"turns/s", "turns_per_s", "%.2f"},
		{"list p50", "list_settle_p50_ms", "%.0f"}, {"list p95", "list_settle_p95_ms", "%.0f"}, {"list max", "list_settle_max_ms", "%.0f"},
	}
	serverCols = []column{
		{"commits", "commits_per_turn", "%.1f"}, {"ins", "tup_inserted_per_turn", "%.1f"}, {"upd", "tup_updated_per_turn", "%.1f"},
		{"del", "tup_deleted_per_turn", "%.1f"}, {"blks", "blks_per_turn", "%.0f"},
		{"cpu ms/turn", "cpu_ms_per_turn", "%.1f"}, {"peak RSS MiB", "peak_rss_mib", "%.0f"},
		{"idle commits/s", "idle_commits_per_s", "%.1f"},
	}
	paceCols = []column{
		{"net lat p50", "net_latency_p50_ms", "%.0f"}, {"net lat p95", "net_latency_p95_ms", "%.0f"},
		{"net lat p99", "net_latency_p99_ms", "%.0f"},
		{"pace over p50", "pace_over_p50_ms", "%.0f"}, {"pace over p95", "pace_over_p95_ms", "%.0f"},
	}
	wireCols = []column{
		{"statements", "statements_per_turn", "%.1f"}, {"transactions", "transactions_per_turn", "%.1f"},
		{"round trips", "round_trips_per_turn", "%.1f"},
	}
)

// Markdown renders the client-side and the server-side table. A cell is
// the median over the runs with [min–max] after it.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "server tree %s, started %s\n\n", short(r.NewTree), r.Started)
	b.WriteString("Client side (ms; latency minus the fixed model time; list = RUN_FINISHED to the list showing the turn settled)\n\n")
	r.table(&b, clientCols, true)
	b.WriteString("\nPacing (ms; net = latency minus the model time the fake upstream really took, from its own send times; pace over = that time minus the paced one, the upstream timer's overshoot)\n\n")
	r.table(&b, paceCols, false)
	b.WriteString("\nServer side (per finished turn over the measured phase; RSS is the process peak)\n\n")
	r.table(&b, serverCols, false)
	if r.counted() {
		b.WriteString("\nOn the wire (per finished turn over the measured phase, counted by the proxy between server and database)\n\n")
		r.table(&b, wireCols, false)
	}
	for _, f := range r.Failures {
		fmt.Fprintf(&b, "\nFAILED: %s\n", f)
	}
	return b.String()
}

func (r Report) table(b *strings.Builder, cols []column, errs bool) {
	b.WriteString("| system | C |")
	for _, c := range cols {
		b.WriteString(" " + c.head + " |")
	}
	if errs {
		b.WriteString(" errors | missed | reconnects |")
	}
	b.WriteString("\n|---|---|" + strings.Repeat("---|", len(cols)))
	if errs {
		b.WriteString("---|---|---|")
	}
	b.WriteString("\n")
	for _, l := range r.Levels {
		fmt.Fprintf(b, "| %s | %d |", l.System, l.Conversations)
		for _, c := range cols {
			s := l.Summary[c.key]
			fmt.Fprintf(b, " "+c.format+" ["+c.format+"–"+c.format+"] |", s.Median, s.Min, s.Max)
		}
		if errs {
			missed, re := 0, 0
			for _, m := range l.Runs {
				missed, re = missed+m.ListMissed, re+m.Reconnects
			}
			fmt.Fprintf(b, " %s | %d | %d |", errorText(l.Errors), missed, re)
		}
		b.WriteString("\n")
	}
}

func (r Report) counted() bool {
	for _, l := range r.Levels {
		for _, m := range l.Runs {
			if m.Counted {
				return true
			}
		}
	}
	return false
}

func errorText(errs map[string]int) string {
	if len(errs) == 0 {
		return "0"
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(errs)) {
		parts = append(parts, fmt.Sprintf("%s×%d", k, errs[k]))
	}
	return strings.Join(parts, " ")
}

func short(s string) string { return s[:min(len(s), 10)] }
