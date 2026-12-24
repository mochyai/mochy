package obs_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/obs"
)

func TestParseAndFormatTraceParent(t *testing.T) {
	t.Parallel()
	const (
		validTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
		validSpan  = "00f067aa0ba902b7"
	)

	validCases := []struct {
		name      string
		raw       string
		wantFlags uint8
		sampled   bool
	}{
		{"v00 sampled", "00-" + validTrace + "-" + validSpan + "-01", 0x01, true},
		{"v00 unsampled", "00-" + validTrace + "-" + validSpan + "-00", 0x00, false},
		{"v00 extra flags bit", "00-" + validTrace + "-" + validSpan + "-03", 0x03, true},
		{"v00 trimmed space and tab", " \t00-" + validTrace + "-" + validSpan + "-01\t ", 0x01, true},
		{"future version 01 no extra", "01-" + validTrace + "-" + validSpan + "-01", 0x01, true},
		{"future version fe with extra fields", "fe-" + validTrace + "-" + validSpan + "-00-extra-tail", 0x00, false},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			sc, ok := obs.ParseTraceParent(tc.raw)
			if !ok {
				t.Fatalf("ParseTraceParent(%q) = false, want true", tc.raw)
			}
			if sc.TraceID != validTrace || sc.SpanID != validSpan || sc.Flags != tc.wantFlags {
				t.Fatalf("ParseTraceParent(%q) = %+v", tc.raw, sc)
			}
			if !sc.Valid() || sc.Sampled() != tc.sampled {
				t.Fatalf("Valid=%v Sampled=%v, want true/%v", sc.Valid(), sc.Sampled(), tc.sampled)
			}
			wantFmt := "00-" + validTrace + "-" + validSpan + "-" + formatHexByte(tc.wantFlags)
			if got := obs.FormatTraceParent(sc); got != wantFmt {
				t.Fatalf("FormatTraceParent = %q, want %q", got, wantFmt)
			}
		})
	}

	invalidCases := []string{
		"",
		"   ",
		"00-" + validTrace + "-" + validSpan,
		"00-" + validTrace + "-" + validSpan + "-01-extra",
		"ff-" + validTrace + "-" + validSpan + "-01",
		"0-" + validTrace + "-" + validSpan + "-01",
		"000-" + validTrace + "-" + validSpan + "-01",
		"0A-" + validTrace + "-" + validSpan + "-01",
		"00-" + "4BF92F3577B34DA6A3CE929D0E0E4736" + "-" + validSpan + "-01",
		"00-" + validTrace + "-" + "00F067AA0BA902B7" + "-01",
		"00-" + validTrace + "-" + validSpan + "-0F",
		"00-00000000000000000000000000000000-" + validSpan + "-01",
		"00-" + validTrace + "-0000000000000000-01",
		"00-" + validTrace[:31] + "-" + validSpan + "-01",
		"00-" + validTrace + "-" + validSpan[:15] + "-01",
		"00-" + validTrace + "-" + validSpan + "-1",
		"00-" + validTrace + "-" + validSpan + "-0g",
		"00-" + validTrace + "-" + validSpan + "-01\n",
	}
	for _, raw := range invalidCases {
		if sc, ok := obs.ParseTraceParent(raw); ok {
			t.Errorf("ParseTraceParent(%q) succeeded with %+v, want false", raw, sc)
		}
	}

	if got := obs.FormatTraceParent(obs.SpanContext{}); got != "" {
		t.Fatalf("FormatTraceParent(zero) = %q, want empty", got)
	}
	if got := obs.SpanContextOf(context.TODO()); got != (obs.SpanContext{}) {
		t.Fatalf("SpanContextOf(empty) = %+v, want zero", got)
	}
	if got := obs.TraceParentOf(context.Background()); got != "" {
		t.Fatalf("TraceParentOf(empty) = %q, want empty", got)
	}

	// Invalid WithSpanContext / WithRemoteTraceParent must be no-ops.
	base := context.Background()
	if got := obs.WithSpanContext(base, obs.SpanContext{TraceID: "bad", SpanID: validSpan}); got != base {
		t.Fatal("invalid WithSpanContext should return ctx unchanged")
	}
	if got := obs.WithRemoteTraceParent(base, "not-a-traceparent"); got != base {
		t.Fatal("invalid WithRemoteTraceParent should return ctx unchanged")
	}

	raw := "00-" + validTrace + "-" + validSpan + "-01"
	ctx := obs.WithRemoteTraceParent(base, raw)
	if got := obs.TraceParentOf(ctx); got != raw {
		t.Fatalf("TraceParentOf = %q, want %q", got, raw)
	}
}

func formatHexByte(b uint8) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[b>>4], digits[b&0x0f]})
}

func TestTracerAndSpanLifecycle(t *testing.T) {
	t.Parallel()
	// Nil tracer and nil span are safe no-ops.
	var nilTracer *obs.Tracer
	ctx, sp := nilTracer.Start(context.Background(), "noop", obs.SpanKindInternal)
	if sp != nil || obs.SpanContextOf(ctx).Valid() {
		t.Fatalf("nil tracer Start = (%v, %v), want no-op", obs.SpanContextOf(ctx), sp)
	}
	sp.SetAttrs(obs.String("k", "v"))
	sp.Fail("ignored")
	sp.Drop()
	sp.End(errors.New("ignored"))

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var exported []obs.SpanData
	tracer := obs.NewTracer(obs.TracerConfig{
		Now: func() time.Time { return now },
		Export: func(d obs.SpanData) {
			mu.Lock()
			exported = append(exported, d)
			mu.Unlock()
		},
	})

	// Root span mints trace & span IDs, stamps start/end, copies attrs.
	initAttrs := []obs.Attr{obs.String("component", "http"), obs.Int("count", 3)}
	rootCtx, rootSpan := tracer.Start(context.Background(), "GET /api/ping", obs.SpanKindServer, initAttrs...)
	initAttrs[0] = obs.String("component", "mutated")
	rootSC := obs.SpanContextOf(rootCtx)
	if !rootSC.Valid() || !rootSC.Sampled() {
		t.Fatalf("root SpanContext = %+v", rootSC)
	}

	// Child span inherits TraceID + Flags and points ParentSpanID to root.
	now = now.Add(50 * time.Millisecond)
	childCtx, childSpan := tracer.Start(rootCtx, "db.query", obs.SpanKindClient, obs.Int("retries", 2), obs.Bool("cached", false))
	childSC := obs.SpanContextOf(childCtx)
	if !childSC.Valid() || childSC.TraceID != rootSC.TraceID || childSC.SpanID == rootSC.SpanID || childSC.Flags != rootSC.Flags {
		t.Fatalf("child SpanContext = %+v, root = %+v", childSC, rootSC)
	}
	childSpan.SetAttrs(obs.String("op", "select"))
	now = now.Add(25 * time.Millisecond)
	childSpan.End(errors.New("boom"))
	// Second End and post-End mutations are ignored.
	childSpan.SetAttrs(obs.String("late", "ignored"))
	childSpan.Fail("late failure")
	childSpan.End(errors.New("second"))

	now = now.Add(25 * time.Millisecond)
	rootSpan.Fail("partial failure")
	rootSpan.End(nil)

	// Dropped span is never exported.
	_, droppedSpan := tracer.Start(rootCtx, "GET /livez", obs.SpanKindServer)
	droppedSpan.Drop()
	droppedSpan.End(nil)

	// Unsampled remote parent propagates unsampled flag, mints new span ID, returns nil span, and suppresses export.
	unsampledCtx := obs.WithRemoteTraceParent(context.Background(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00")
	unsampledChildCtx, unsampledSpan := tracer.Start(unsampledCtx, "unsampled", obs.SpanKindServer)
	if unsampledSpan != nil {
		t.Fatal("unsampled span must be nil when unsampled")
	}
	unsampledSC := obs.SpanContextOf(unsampledChildCtx)
	if !unsampledSC.Valid() || unsampledSC.Sampled() {
		t.Fatalf("unsampled child SpanContext = %+v, want valid unsampled", unsampledSC)
	}
	if unsampledSC.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || unsampledSC.SpanID == "00f067aa0ba902b7" {
		t.Fatalf("unsampled child IDs = %+v, want inherited trace and fresh span", unsampledSC)
	}
	unsampledSpan.End(nil)

	if len(exported) != 2 {
		t.Fatalf("exported %d spans, want 2: %+v", len(exported), exported)
	}

	gotChild := exported[0]
	if gotChild.TraceID != rootSC.TraceID || gotChild.SpanID != childSC.SpanID || gotChild.ParentSpanID != rootSC.SpanID {
		t.Fatalf("child IDs mismatch: %+v", gotChild)
	}
	if gotChild.Name != "db.query" || gotChild.Kind != obs.SpanKindClient {
		t.Fatalf("child name/kind = %q/%d", gotChild.Name, gotChild.Kind)
	}
	if !gotChild.Err || gotChild.ErrMsg != "boom" {
		t.Fatalf("child err = %v/%q, want true/boom", gotChild.Err, gotChild.ErrMsg)
	}
	if gotChild.End.Sub(gotChild.Start) != 25*time.Millisecond {
		t.Fatalf("child duration = %v, want 25ms", gotChild.End.Sub(gotChild.Start))
	}
	if len(gotChild.Attrs) != 3 {
		t.Fatalf("child attrs len = %d, want 3: %+v", len(gotChild.Attrs), gotChild.Attrs)
	}

	gotRoot := exported[1]
	if gotRoot.ParentSpanID != "" || !gotRoot.Err || gotRoot.ErrMsg != "partial failure" {
		t.Fatalf("root span = %+v", gotRoot)
	}
	if gotRoot.Attrs[0].Str != "http" {
		t.Fatalf("root initial attrs were mutated by caller slice: %+v", gotRoot.Attrs)
	}
	if gotRoot.End.Sub(gotRoot.Start) != 100*time.Millisecond {
		t.Fatalf("root duration = %v, want 100ms", gotRoot.End.Sub(gotRoot.Start))
	}
}

func TestSpanConcurrentRace(t *testing.T) {
	t.Parallel()
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    func() time.Time { return time.Unix(1000, 0) },
		Export: func(obs.SpanData) {},
	})
	_, sp := tracer.Start(context.Background(), "race", obs.SpanKindInternal)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sp.SetAttrs(obs.String("k", "v"))
			sp.Fail("oops")
			sp.End(nil)
		}()
	}
	wg.Wait()
}

func TestTracerNoExportFastPath(t *testing.T) {
	tracer := obs.NewTracer(obs.TracerConfig{
		Now: func() time.Time { return time.Unix(1000, 0) },
	})

	// Root without parent mints trace/span IDs with nil Span.
	rootCtx, sp := tracer.Start(context.Background(), "root", obs.SpanKindInternal)
	if sp != nil {
		t.Fatal("no-export root span must be nil")
	}
	rootSC := obs.SpanContextOf(rootCtx)
	if !rootSC.Valid() || !rootSC.Sampled() {
		t.Fatalf("no-export root SpanContext = %+v, want valid sampled", rootSC)
	}

	// Server and Consumer children mint a fresh SpanID while keeping TraceID and Flags.
	for _, kind := range []obs.SpanKind{obs.SpanKindServer, obs.SpanKindConsumer} {
		childCtx, childSp := tracer.Start(rootCtx, "boundary", kind)
		if childSp != nil {
			t.Fatalf("kind %d span must be nil when export is nil", kind)
		}
		childSC := obs.SpanContextOf(childCtx)
		if !childSC.Valid() || childSC.TraceID != rootSC.TraceID || childSC.SpanID == rootSC.SpanID || childSC.Flags != rootSC.Flags {
			t.Fatalf("kind %d SpanContext = %+v, root = %+v", kind, childSC, rootSC)
		}
	}

	// Internal and Client children reuse rootCtx with 0 allocs and nil Span.
	for _, kind := range []obs.SpanKind{obs.SpanKindInternal, obs.SpanKindClient, obs.SpanKindProducer} {
		childCtx, childSp := tracer.Start(rootCtx, "child", kind)
		if childCtx != rootCtx || childSp != nil {
			t.Fatalf("kind %d returned (%v, %v), want (rootCtx, nil)", kind, childCtx, childSp)
		}
		allocs := testing.AllocsPerRun(100, func() {
			c, s := tracer.Start(rootCtx, "child", kind)
			if c != rootCtx || s != nil {
				t.Fatal("unexpected allocation path")
			}
		})
		if allocs != 0 {
			t.Fatalf("kind %d no-export child allocs = %v, want 0", kind, allocs)
		}
	}

	// With an active exporter, an unsampled trace also takes the 0-alloc fast path
	// for Internal/Client/Producer children while Server/Consumer still mint a fresh SpanID.
	var exported int
	activeTracer := obs.NewTracer(obs.TracerConfig{
		Now:    func() time.Time { return time.Unix(1000, 0) },
		Export: func(obs.SpanData) { exported++ },
	})
	unsampledCtx := obs.WithRemoteTraceParent(context.Background(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00")
	unsampledSC := obs.SpanContextOf(unsampledCtx)
	for _, kind := range []obs.SpanKind{obs.SpanKindServer, obs.SpanKindConsumer} {
		entryCtx, entrySp := activeTracer.Start(unsampledCtx, "entry", kind)
		if entrySp != nil {
			t.Fatalf("unsampled kind %d span must be nil", kind)
		}
		entrySC := obs.SpanContextOf(entryCtx)
		if !entrySC.Valid() || entrySC.Sampled() || entrySC.TraceID != unsampledSC.TraceID || entrySC.SpanID == unsampledSC.SpanID {
			t.Fatalf("unsampled kind %d SpanContext = %+v, parent = %+v", kind, entrySC, unsampledSC)
		}
	}
	for _, kind := range []obs.SpanKind{obs.SpanKindInternal, obs.SpanKindClient, obs.SpanKindProducer} {
		childCtx, childSp := activeTracer.Start(unsampledCtx, "child", kind)
		if childCtx != unsampledCtx || childSp != nil {
			t.Fatalf("unsampled kind %d returned (%v, %v), want (unsampledCtx, nil)", kind, childCtx, childSp)
		}
		allocs := testing.AllocsPerRun(100, func() {
			c, s := activeTracer.Start(unsampledCtx, "child", kind)
			if c != unsampledCtx || s != nil {
				t.Fatal("unexpected allocation path on unsampled child")
			}
		})
		if allocs != 0 {
			t.Fatalf("unsampled kind %d child allocs = %v, want 0", kind, allocs)
		}
	}
	if exported != 0 {
		t.Fatalf("unsampled trace exported %d spans, want 0", exported)
	}
}

func TestParseTraceParentZeroAllocs(t *testing.T) {
	valid := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	hostile := "00-" + strings.Repeat("a-", 8192) + "01"
	if _, ok := obs.ParseTraceParent(hostile); ok {
		t.Fatal("hostile huge traceparent unexpectedly parsed")
	}

	for name, input := range map[string]string{
		"valid":   valid,
		"hostile": hostile,
	} {
		allocs := testing.AllocsPerRun(100, func() {
			_, _ = obs.ParseTraceParent(input)
		})
		if allocs != 0 {
			t.Fatalf("ParseTraceParent(%s) allocs = %v, want 0", name, allocs)
		}
	}
}

func TestSpanErrorMessageTruncatedUTF8(t *testing.T) {
	t.Parallel()
	var exported []obs.SpanData
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    func() time.Time { return time.Unix(1000, 0) },
		Export: func(d obs.SpanData) { exported = append(exported, d) },
	})

	// 3-byte runes ("界" = 3 bytes) + leading "a" so byte 256 falls inside a rune.
	longUTF8 := "a" + strings.Repeat("界", 100)

	_, s1 := tracer.Start(context.Background(), "fail", obs.SpanKindInternal)
	s1.Fail(longUTF8)
	s1.End(nil)

	_, s2 := tracer.Start(context.Background(), "end-err", obs.SpanKindInternal)
	s2.End(errors.New(longUTF8))

	if len(exported) != 2 {
		t.Fatalf("exported = %d, want 2", len(exported))
	}
	for i, sp := range exported {
		if !sp.Err {
			t.Fatalf("span %d Err = false", i)
		}
		if len(sp.ErrMsg) == 0 || len(sp.ErrMsg) > 256 {
			t.Fatalf("span %d ErrMsg len = %d, want 1..256", i, len(sp.ErrMsg))
		}
		if !utf8.ValidString(sp.ErrMsg) {
			t.Fatalf("span %d ErrMsg is invalid UTF-8: %q", i, sp.ErrMsg)
		}
		if !strings.HasPrefix(longUTF8, sp.ErrMsg) {
			t.Fatalf("span %d ErrMsg is not a prefix of original", i)
		}
	}
}
