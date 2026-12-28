// Package dockertest gates the tests that need a real Docker daemon: they
// skip without one, unless MOCHY_REQUIRE_DOCKER=1 turns the skip into a
// failure, so a run that must prove the Docker sandbox (CI) cannot report
// the skipped cases as passing.
package dockertest

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
)

// RequireDockerEnv, set to 1, makes a missing daemon fail the test.
const RequireDockerEnv = "MOCHY_REQUIRE_DOCKER"

// LabelPrefix labels every container the tests create, so a crashed run's
// leftovers are told from anything else on the daemon.
const LabelPrefix = "mochytest"

// Config is the backend the tests run: the deployment's defaults (the
// default image included) under the test label prefix.
func Config() docker.Config {
	c := docker.Defaults
	c.LabelPrefix = LabelPrefix
	return c
}

// New connects a Provider with Config, or skips (fails, when required)
// when no daemon answers. The provider is closed when t ends.
func New(t testing.TB) *docker.Provider {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := docker.New(Config(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil {
		if err = p.Ping(ctx); err != nil {
			p.Close()
		}
	}
	if err != nil {
		if os.Getenv(RequireDockerEnv) == "1" {
			t.Fatalf("docker is not available and %s=1: %v", RequireDockerEnv, err)
		}
		t.Skipf("docker is not available: %v", err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}
