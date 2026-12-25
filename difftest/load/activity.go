package load

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// branch is the latest list state of one session.
type branch struct {
	running bool
	preview string    // last_message
	at      time.Time // when the frame that set it was read
}

// activity follows GET /activity/stream. Frames are a snapshot and then
// trees deltas of {trees: {tree: {branches: [...]}}}; a branch is keyed by
// its branch_id.
type activity struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	branches   map[string]branch
	frames     int
	reconnects int           // streams the server ended that were opened again
	changed    chan struct{} // closed and replaced on every frame
}

// watchActivity follows the stream and, as the frontend does, opens it
// again whenever the server ends it; each new stream starts with a
// snapshot. It fails only when the first stream cannot be opened.
func watchActivity(p *proc) (*activity, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a := &activity{cancel: cancel, done: make(chan struct{}), branches: map[string]branch{}, changed: make(chan struct{})}
	body, err := openActivity(ctx, p)
	if err != nil {
		cancel()
		return nil, err
	}
	go func() {
		defer close(a.done)
		for {
			_ = readSSE(body, func(data []byte) bool { a.apply(data, time.Now()); return true })
			body.Close()
			for {
				if ctx.Err() != nil {
					return
				}
				if body, err = openActivity(ctx, p); err == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			a.mu.Lock()
			a.reconnects++
			a.mu.Unlock()
		}
	}()
	return a, nil
}

func openActivity(ctx context.Context, p *proc) (io.ReadCloser, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/activity/stream", nil)
	req.Header.Set("Accept", "text/event-stream")
	p.auth(req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("load: activity stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("load: activity stream: status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (a *activity) close() { a.cancel(); <-a.done }

func (a *activity) apply(data []byte, at time.Time) {
	var f struct {
		Trees map[string]struct {
			Deleted   bool `json:"deleted"`
			Unchanged bool `json:"unchanged"`
			Branches  []struct {
				BranchID    string `json:"branch_id"`
				Running     bool   `json:"running"`
				LastMessage string `json:"last_message"`
			} `json:"branches"`
		} `json:"trees"`
	}
	if json.Unmarshal(data, &f) != nil || f.Trees == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, tree := range f.Trees {
		if tree.Deleted || tree.Unchanged {
			continue
		}
		for _, b := range tree.Branches {
			old, seen := a.branches[b.BranchID]
			if seen && old.running == b.Running && old.preview == b.LastMessage {
				continue // an unchanged branch keeps the time it changed
			}
			a.branches[b.BranchID] = branch{running: b.Running, preview: b.LastMessage, at: at}
		}
	}
	a.frames++
	close(a.changed)
	a.changed = make(chan struct{})
}

// settled waits until session is listed as not running with a preview that
// holds token, and returns when the frame that showed it was read.
func (a *activity) settled(session, token string, timeout time.Duration) (time.Time, bool) {
	deadline := time.After(timeout)
	for {
		a.mu.Lock()
		b, ok := a.branches[session]
		changed := a.changed
		a.mu.Unlock()
		if ok && !b.running && strings.Contains(b.preview, token) {
			return b.at, true
		}
		select {
		case <-changed:
		case <-deadline:
			return time.Time{}, false
		}
	}
}

// counts returns the frames read and the reconnects so far.
func (a *activity) counts() (frames, reconnects int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.frames, a.reconnects
}
