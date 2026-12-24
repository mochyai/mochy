//go:build darwin || linux || windows

package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
)

// freeOr keeps a free address and falls back when another program holds
// it.
func TestFreeOr(t *testing.T) {
	t.Parallel()
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if got := freeOr(held.Addr().String(), "127.0.0.1:0"); got != "127.0.0.1:0" {
		t.Errorf("taken: %s, want the fallback", got)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	if got := freeOr(free, "127.0.0.1:0"); got != free {
		t.Errorf("free: %s, want %s", got, free)
	}
}

// Without --listen the desktop listens on its install's own port, so the
// page's origin is the same every launch; a taken port moves it.
func TestDefaultListenIsInstallPort(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := testConfig(dir)
	cfg.Listen = ""
	d, err := newDesktop(cfg, procEnv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := hostdata.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := sd.InstallID()
	if err != nil {
		t.Fatal(err)
	}
	want := domain.DesktopListen(id)
	if got := d.in.Cfg.Listen; got != want && freeOr(want, "") != "" {
		t.Fatalf("listen %s, want %s", got, want)
	}
}

// serve tells the window layer the page's origin once it is served, with a
// source of distinct tickets and a count of the runs going on, none yet.
func TestServeReportsPage(t *testing.T) {
	t.Parallel()
	dir := migratedTempDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inst, err := claim(ctx, testConfig(dir), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Release()
	type page struct {
		base   string
		ticket func() string
		runs   func(context.Context) (int, error)
	}
	got := make(chan page, 1)
	done := make(chan error, 1)
	sh := shell{open: ignoreOpen, serving: func(base string, ticket func() string, runs func(context.Context) (int, error)) {
		got <- page{base, ticket, runs}
	}}
	go func() {
		_, err := serve(ctx, testConfig(dir), inst, sh, procEnv)
		done <- err
	}()
	var p page
	select {
	case p = <-got:
	case err := <-done:
		t.Fatalf("serve ended: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("never served")
	}
	resp, err := testClient.Get(p.base + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("%s/readyz = %d", p.base, resp.StatusCode)
	}
	if a, b := p.ticket(), p.ticket(); a == "" || a == b {
		t.Errorf("tickets %q, %q; want distinct", a, b)
	}
	if p.runs == nil {
		t.Fatal("no count of running tasks")
	}
	if n, err := p.runs(ctx); err != nil || n != 0 {
		t.Errorf("running tasks = %d, %v; want none", n, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}
