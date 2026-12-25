package wiretest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// wireProc is one assembled server over a shared store, its readiness
// set by the test as Boot's Process would be. Its HTTP is served by a
// test server; its work loops run only after start.
type wireProc struct {
	t      *testing.T
	rt     app.Runtime
	srv    *httptest.Server
	client *http.Client
}

func newWireProcWith(t *testing.T, db store.DB, opt wire.Options) *wireProc {
	t.Helper()
	rt := assembleWith(t, db, opt)
	p := &wireProc{t: t, rt: rt, srv: httptest.NewServer(rt.Handler()), client: &http.Client{Timeout: 30 * time.Second}}
	t.Cleanup(p.srv.Close)
	return p
}

func (p *wireProc) start() {
	p.t.Helper()
	if err := p.rt.Start(p.t.Context()); err != nil {
		p.t.Fatal(err)
	}
}

func (p *wireProc) request(method, path string, body any) *http.Request {
	p.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(p.t.Context(), method, p.srv.URL+path, r)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return req
}

// call sends a JSON request and decodes a JSON answer into out (nil skips).
func (p *wireProc) call(method, path string, body any, want int, out any) {
	p.t.Helper()
	resp, err := p.client.Do(p.request(method, path, body))
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		p.t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			p.t.Fatalf("%s %s: %s: %v", method, path, b, err)
		}
	}
}

// frame is one SSE event.
type frame struct {
	id string
	ev map[string]any
}

func (f frame) typ() string { s, _ := f.ev["type"].(string); return s }

// runStream is an open native event stream.
type runStream struct {
	t    *testing.T
	resp *http.Response
	sc   *bufio.Scanner
}

// open sends req and returns its stream; a status other than 200 fails.
func (p *wireProc) open(req *http.Request) *runStream {
	p.t.Helper()
	resp, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(resp.Body)
		p.t.Fatalf("%s %s = %d %s, want a stream", req.Method, req.URL.Path, resp.StatusCode, b)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	return &runStream{t: p.t, resp: resp, sc: sc}
}

// next reads the next frame; ok is false at the end of the stream.
func (s *runStream) next() (frame, bool) {
	var f frame
	for s.sc.Scan() {
		line := s.sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			f.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &f.ev); err != nil {
				s.t.Fatalf("frame %q: %v", line, err)
			}
			return f, true
		}
	}
	return f, false
}

// rest reads the stream to its end.
func (s *runStream) rest() []frame {
	var fs []frame
	for f, ok := s.next(); ok; f, ok = s.next() {
		fs = append(fs, f)
	}
	return fs
}

func types(fs []frame) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.typ()
	}
	return out
}

// lastID is the id of the last frame of fs that has one.
func lastID(fs []frame) string {
	for i := len(fs) - 1; i >= 0; i-- {
		if fs[i].id != "" {
			return fs[i].id
		}
	}
	return ""
}

const (
	branchesPath = "/api/branches/"
	activityPath = "/api/activity/list"
)

type branchPart struct {
	T    string `json:"t"`
	Text string `json:"text"`
	Key  string `json:"key"`
	Ref  string `json:"ref"`
}

type branchNode struct {
	ID    string       `json:"id"`
	Role  string       `json:"role"`
	Parts []branchPart `json:"parts"`
}

func (n branchNode) text() string {
	var b strings.Builder
	for _, p := range n.Parts {
		if p.T == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

type branchMessage struct {
	No       int64      `json:"no"`
	ParentNo int64      `json:"parent_no"`
	Node     branchNode `json:"node"`
}

type branchHistory struct {
	Messages []branchMessage `json:"messages"`
}

// runResult is one finished native run: its ids and frames.
type runResult struct {
	tree, branch, run, exec string
	frames                  []frame
}

// admit starts a new tree when branch is empty, or sends a message on branch.
func (p *wireProc) admit(branch string, body map[string]any) nativeAdmission {
	p.t.Helper()
	path := "/api/trees"
	if branch != "" {
		path = branchesPath + branch + "/messages"
	}
	var adm nativeAdmission
	p.call(http.MethodPost, path, body, http.StatusAccepted, &adm)
	return adm
}

// openRun opens the native SSE stream pinned to adm.Run.
func (p *wireProc) openRun(adm nativeAdmission) *runStream {
	p.t.Helper()
	q := url.Values{"run": {adm.Run}}
	return p.open(p.request(http.MethodGet, branchesPath+url.PathEscape(adm.Branch)+"/events?"+q.Encode(), nil))
}

// startRun admits a run and immediately opens its SSE stream.
func (p *wireProc) startRun(branch string, body map[string]any) (nativeAdmission, *runStream) {
	p.t.Helper()
	adm := p.admit(branch, body)
	return adm, p.openRun(adm)
}

// send admits body on branch (or a new tree if empty) and reads its stream to the end.
func (p *wireProc) send(branch string, body map[string]any) runResult {
	p.t.Helper()
	adm, st := p.startRun(branch, body)
	fs := st.rest()
	if len(fs) == 0 || fs[0].typ() != "RUN_STARTED" {
		p.t.Fatalf("chat stream = %v, want RUN_STARTED first", types(fs))
	}
	if end := fs[len(fs)-1]; end.typ() != "RUN_FINISHED" {
		p.t.Fatalf("chat ended %v (%v)", end.ev, types(fs))
	}
	return runResult{tree: adm.Tree, branch: adm.Branch, run: adm.Run, exec: adm.Exec, frames: fs}
}

func (p *wireProc) history(branch string) branchHistory {
	p.t.Helper()
	var h branchHistory
	p.call(http.MethodGet, branchesPath+branch+"/messages", nil, http.StatusOK, &h)
	return h
}

func reached(t *testing.T, g *fakeoai.Gate) {
	t.Helper()
	select {
	case <-g.Reached():
	case <-time.After(15 * time.Second):
		t.Fatal("upstream gate not reached")
	}
}

type activityRun struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	Final  int64  `json:"final_message_id"`
}

type activityEntry struct {
	Branch      string        `json:"branch_id"`
	Tree        string        `json:"tree_id"`
	Title       string        `json:"title"`
	LastMessage string        `json:"last_message"`
	Pinned      bool          `json:"pinned"`
	UpdatedAt   string        `json:"updated_at"`
	Running     bool          `json:"running"`
	HasUnread   bool          `json:"has_unread"`
	Marked      bool          `json:"marked_unread"`
	ActiveRun   *activityRun  `json:"active_run"`
	LatestRun   *activityRun  `json:"latest_run"`
	UnreadRuns  []activityRun `json:"unread_runs"`
	PathEnd     int64         `json:"path_end"`
	Responders  []struct {
		Model string `json:"model"`
	} `json:"responders"`
}

type activityTree struct {
	Deleted  bool            `json:"deleted"`
	Version  int64           `json:"version"`
	Branches []activityEntry `json:"branches"`
}

type activitySnapshot struct {
	Trees map[string]activityTree `json:"trees"`
}

func upDeploy(up *fakeoai.Server) *wire.DeployConfig { return upDeployAt(up.URL()) }

// upDeployAt is the deployment whose one channel is the OpenAI-format
// upstream at baseURL.
func upDeployAt(baseURL string) *wire.DeployConfig {
	return &wire.DeployConfig{DefaultModel: "up-model", Channels: []wire.DeployChannel{{ID: "up", Name: "up", Format: "openai",
		BaseURL: baseURL, Key: kernel.NewSecret("sk-up"), Models: []wire.DeployBinding{{ID: "up-model"}}}}}
}

// upCall is one decoded upstream request: its messages and tool names.
type upCall struct {
	Model    string
	Messages []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	Tools []struct {
		Function struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Parameters  any    `json:"parameters"`
		} `json:"function"`
	}
}
