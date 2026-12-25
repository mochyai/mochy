package load

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// client is shared by every conversation; one connection per stream.
var client = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 256, MaxConnsPerHost: 0}}

// Result is one measured turn.
type Result struct {
	Conv, Index int
	Tool        bool
	Session     string
	Latency     time.Duration // send to RUN_FINISHED
	FirstFrame  time.Duration // send to the first SSE data line
	Finished    time.Time     // when RUN_FINISHED was read
	Err         string        // empty, http_<status>, conn, queued, RUN_ERROR:<code>, eof
}

// chatBody is a native POST /trees or POST /branches/{id}/messages body: an
// inline agent-mode message offering the runner tool group. A computer turn
// also offers the agent group, and machine mounts that computer on the
// request.
func chatBody(key, text string, computer bool, machine string) map[string]any {
	tools := []string{"runner"}
	if computer {
		tools = []string{"runner", "agent"}
	}
	b := map[string]any{
		"key":     key,
		"message": map[string]any{"content": text},
		"agent": map[string]any{
			"model": model,
			"inline": map[string]any{
				"instructions": "",
				"tools":        tools,
				"skills":       []string{},
			},
		},
	}
	if machine != "" {
		b["mount"] = machine
	}
	return b
}

// admitResp is the 202 Accepted body returned by native run admission routes.
type admitResp struct {
	Run    string `json:"run"`
	Tree   string `json:"tree"`
	Branch string `json:"branch"`
	Item   string `json:"item"`
	Queued bool   `json:"queued"`
}

// admitPath returns the native admission route for branch: POST /trees for a
// new conversation, POST /branches/{id}/messages for a follow-up.
func admitPath(branch string) string {
	if branch == "" {
		return "/trees"
	}
	return "/branches/" + branch + "/messages"
}

// sendTurn admits one turn via the native REST API and reads its SSE stream
// to RUN_FINISHED.
func sendTurn(ctx context.Context, p *proc, run, session string, t Turn) Result {
	r := Result{Conv: t.Conv, Index: t.Index, Tool: t.Tool, Session: session}
	raw, _ := json.Marshal(chatBody(run, t.Text, t.Computer, t.Machine))
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.api+admitPath(session), bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	p.auth(req)
	sent := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		r.Err = "conn"
		return r
	}
	admitRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		r.Err = fmt.Sprintf("http_%d", resp.StatusCode)
		return r
	}
	var admitted admitResp
	if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" {
		r.Err = "bad_admit"
		return r
	}
	r.Session = admitted.Branch
	if admitted.Queued || admitted.Run == "" {
		r.Err = "queued"
		return r
	}

	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
	sreq.Header.Set("Accept", "text/event-stream")
	p.auth(sreq)
	sresp, err := client.Do(sreq)
	if err != nil {
		r.Err = "conn"
		return r
	}
	defer sresp.Body.Close()
	if sresp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, sresp.Body)
		r.Err = fmt.Sprintf("http_%d", sresp.StatusCode)
		return r
	}
	r.Err = "eof"
	_ = readSSE(sresp.Body, func(data []byte) bool {
		if r.FirstFrame == 0 {
			r.FirstFrame = time.Since(sent)
		}
		var ev struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			Code      string `json:"code"`
		}
		_ = json.Unmarshal(data, &ev)
		switch ev.Type {
		case "RUN_STARTED":
			if ev.SessionID != "" {
				r.Session = ev.SessionID
			}
		case "RUN_FINISHED":
			r.Finished = time.Now()
			r.Latency, r.Err = r.Finished.Sub(sent), ""
			return false
		case "RUN_ERROR":
			r.Err = "RUN_ERROR:" + ev.Code
			return false
		}
		return true
	})
	return r
}

// readSSE calls fn with each event's data (multi-line data joined by \n)
// until fn returns false or the body ends.
func readSSE(body io.Reader, fn func(data []byte) bool) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(data) > 0 && !fn([]byte(strings.Join(data, "\n"))) {
				return nil
			}
			data = data[:0]
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
		}
	}
	if len(data) > 0 {
		fn([]byte(strings.Join(data, "\n")))
	}
	return sc.Err()
}
