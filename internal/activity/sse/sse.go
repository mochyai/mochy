// Package sse is the account activity stream: GET and POST /activity/stream.
// The first frame is the snapshot (full for GET, anchored head page with
// optional known-version elision for POST), then trees frames carrying each
// changed tree whole (a gone one deleted), plus pref-changed frames. Events
// carry no id: a reconnect starts again from the snapshot. A comment keepalive
// goes out every httpkit.Keepalive and never reads the store; a stalled
// client ends its stream at httpkit.WriteTimeout. Feed health (live,
// syncing, offline) is the client's to derive from the connection.
package sse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

const maxStreamBody = 256 << 10

// Event names.
const (
	EventSnapshot = "snapshot"
	EventTrees    = "trees"
	EventPref     = "pref-changed"
)

// Watcher is what the route calls; *app.FollowFeed satisfies it.
type Watcher interface {
	WatchWith(ctx context.Context, p kernel.Principal, opts app.WatchOptions) <-chan app.Frame
}

// PrefJSON is a pref-changed frame; topic "*" asks the client to re-read
// every preference, and paths optionally narrows the topic.
type PrefJSON struct {
	Topic string   `json:"topic"`
	Paths []string `json:"paths,omitempty"`
}

type streamRequestJSON struct {
	Limit *int                         `json:"limit"`
	Known map[kernel.TreeID]kernel.Seq `json:"known"`
}

// Register adds the GET and POST stream routes to mux. A nil w, a
// deployment without a Hint subscription, answers 503.
func Register(mux *http.ServeMux, w Watcher) {
	mux.HandleFunc("GET /activity/stream", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := authStream(rw, r, w)
		if !ok {
			return
		}
		serveStream(rw, r, w, p, app.WatchOptions{}, nil)
	})
	mux.HandleFunc("POST /activity/stream", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := authStream(rw, r, w)
		if !ok {
			return
		}
		opts, known, err := decodeStreamRequest(rw, r)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		serveStream(rw, r, w, p, opts, known)
	})
}

func authStream(rw http.ResponseWriter, r *http.Request, w Watcher) (kernel.Principal, bool) {
	if w == nil {
		http.Error(rw, "activity stream unavailable", http.StatusServiceUnavailable)
		return kernel.Principal{}, false
	}
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		http.Error(rw, "unauthenticated", http.StatusUnauthorized)
		return kernel.Principal{}, false
	}
	return p, true
}

func decodeStreamRequest(rw http.ResponseWriter, r *http.Request) (app.WatchOptions, map[kernel.TreeID]kernel.Seq, error) {
	data, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxStreamBody))
	if err != nil {
		return app.WatchOptions{}, nil, err
	}
	var req streamRequestJSON
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return app.WatchOptions{}, nil, fmt.Errorf("invalid stream request: %w", err)
	}
	if dec.More() {
		return app.WatchOptions{}, nil, errors.New("trailing data after stream request")
	}
	limit := app.DefaultPageLimit
	if req.Limit != nil {
		if *req.Limit < 1 {
			return app.WatchOptions{}, nil, errors.New("limit must be a positive integer")
		}
		limit = min(*req.Limit, app.MaxPageLimit)
	}
	for id, v := range req.Known {
		if id == "" || v < 0 {
			return app.WatchOptions{}, nil, errors.New("invalid known map entry")
		}
	}
	return app.WatchOptions{Limit: limit}, req.Known, nil
}

func serveStream(rw http.ResponseWriter, r *http.Request, w Watcher, p kernel.Principal, opts app.WatchOptions, known map[kernel.TreeID]kernel.Seq) {
	// The headers go out before the feed is read, so the client sees the
	// stream open while the snapshot is built.
	out := httpkit.StartSSE(r.Context(), rw)
	ctx := out.Context()
	frames := w.WatchWith(ctx, p, opts)
	stop := out.Keepalive(httpkit.Keepalive)
	defer stop()
	s := stream{out: out, known: known}
	_ = s.run(ctx, frames) // the client left, a write failed or the feed closed; the headers are sent, so there is no one to tell, and the client reconnects
}

type stream struct {
	out   *httpkit.SSE
	known map[kernel.TreeID]kernel.Seq
}

var errClosed = errors.New("sse: feed closed the stream")

// run writes every frame of ch until ctx, the stream's, ends (a failed
// write, the keepalive's included, ends it) or the feed closes ch (the
// client reconnects).
func (s stream) run(ctx context.Context, ch <-chan app.Frame) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-ch:
			if !ok {
				return errClosed
			}
			if err := s.frame(f); err != nil {
				return err
			}
		}
	}
}

func (s stream) frame(f app.Frame) error {
	switch {
	case f.Snapshot != nil:
		v, err := app.SnapshotView(*f.Snapshot, s.known)
		if err != nil {
			// The server's own fault, not the client leaving: serveStream
			// drops run's error, so it is said here.
			slog.Error("activity: snapshot frame", "err", err)
			return err
		}
		return s.event(EventSnapshot, v)
	case f.Trees != nil:
		return s.event(EventTrees, app.TreesView(f.Trees))
	case f.PrefChanged != nil:
		return s.event(EventPref, PrefJSON{Topic: f.PrefChanged.Topic, Paths: f.PrefChanged.Paths})
	}
	return nil
}

// event writes one SSE event.
func (s stream) event(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.out.Event(name, data)
}
