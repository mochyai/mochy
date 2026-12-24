//go:build darwin || linux || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/obs"
)

func TestNewLogHandlerFormatsLevelsAndCorrelation(t *testing.T) {
	var textBuf bytes.Buffer
	lvl, asJSON, err := parseLogOptions("info", "text")
	if err != nil {
		t.Fatal(err)
	}
	const (
		deskTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		deskSpanID  = "00f067aa0ba902b7"
	)
	th := newLogHandler(&textBuf, lvl, asJSON)
	ctx := obs.WithSpanContext(context.Background(), obs.SpanContext{
		TraceID: deskTraceID,
		SpanID:  deskSpanID,
		Flags:   obs.TraceFlagSampled,
	})
	ctx = obs.WithRun(ctx, "desk-run-1")
	tlog := slog.New(th)
	tlog.DebugContext(ctx, "filtered")
	tlog.InfoContext(ctx, "hello", "k", "v")
	out := textBuf.String()
	if strings.Contains(out, "filtered") {
		t.Fatalf("info logger emitted debug record: %s", out)
	}
	for _, want := range []string{"msg=hello", "k=v", "trace_id=" + deskTraceID, "span_id=" + deskSpanID, "run_id=desk-run-1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text log %q missing %q", out, want)
		}
	}

	var jsonBuf bytes.Buffer
	lvl, asJSON, err = parseLogOptions("debug", "json")
	if err != nil {
		t.Fatal(err)
	}
	jh := newLogHandler(&jsonBuf, lvl, asJSON)
	slog.New(jh).DebugContext(ctx, "dbg")
	var rec map[string]any
	if err := json.Unmarshal(jsonBuf.Bytes(), &rec); err != nil {
		t.Fatalf("json log invalid: %v (%s)", err, jsonBuf.String())
	}
	if rec["level"] != "DEBUG" || rec["msg"] != "dbg" || rec["trace_id"] != deskTraceID || rec["span_id"] != deskSpanID || rec["run_id"] != "desk-run-1" {
		t.Fatalf("json log = %v", rec)
	}

	if _, _, err := parseLogOptions("bad", "text"); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("bad level err = %v, want ErrInvalidConfig", err)
	}
	if _, _, err := parseLogOptions("info", "yaml"); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("bad format err = %v, want ErrInvalidConfig", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("invalid handle") }

// logTee keeps writing to the log file even when stderr has no valid console
// handle (as happens under the Windows GUI subsystem).
func TestLogTeeWritesFileWhenConsoleFails(t *testing.T) {
	var file bytes.Buffer
	tee := logTee{file: &file, console: failingWriter{}}
	msg := "desktop: listening on 127.0.0.1:20000\n"
	n, err := tee.Write([]byte(msg))
	if err != nil || n != len(msg) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(msg))
	}
	if file.String() != msg {
		t.Fatalf("file = %q, want %q", file.String(), msg)
	}
}
