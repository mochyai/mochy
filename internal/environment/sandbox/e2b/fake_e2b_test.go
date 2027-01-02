//go:build darwin || linux

package e2b_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const mockAPIKey = "e2b_test_secret_key"

// mockE2BServer implements an in-process E2B Control Plane + envd Connect-RPC
// server backed by real temp dirs and real local child processes.
type mockE2BServer struct {
	t        *testing.T
	baseDir  string
	ctrlSrv  *httptest.Server
	envdSrv  *httptest.Server
	apiKey   string
	pageSize int
	nowFn    func() time.Time

	down          atomic.Bool
	force502      atomic.Bool
	gzipEvents    atomic.Bool
	failTimeout   atomic.Bool
	emptyToken    atomic.Bool
	earlyDialExit atomic.Bool
	fileGetCalls  atomic.Int64

	mu               sync.Mutex
	seq              int
	sandboxes        map[string]*mockSandbox
	idem             map[string]string
	unresponsiveOnce map[string]bool
	createReqs       []map[string]any
	connectReqs      []map[string]any
	timeoutCalls     int
	onTimeout        func(sandboxID string)
	lastEnvdHeaders  http.Header
}

type mockSandbox struct {
	id         string
	templateID string
	token      string
	state      string // "running" | "paused"
	startedAt  string
	endAt      string
	metadata   map[string]string
	homeDir    string
	recDir     string
	mu         sync.Mutex
	procs      map[uint32]*mockProc
}

type mockProc struct {
	pid     uint32
	cmd     *exec.Cmd
	pgid    int
	stdin   io.WriteCloser
	pty     *os.File
	done    chan struct{}
	exitErr error
}

func (m *mockE2BServer) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn().UTC()
	}
	return time.Now().UTC()
}

func newMockE2BServer(t *testing.T) *mockE2BServer {
	t.Helper()
	m := &mockE2BServer{
		t:                t,
		baseDir:          t.TempDir(),
		apiKey:           mockAPIKey,
		sandboxes:        map[string]*mockSandbox{},
		idem:             map[string]string{},
		unresponsiveOnce: map[string]bool{},
	}
	m.ctrlSrv = httptest.NewServer(http.HandlerFunc(m.handleControl))
	m.envdSrv = httptest.NewServer(http.HandlerFunc(m.handleEnvd))
	t.Cleanup(func() {
		m.killAll()
		m.envdSrv.Close()
		m.ctrlSrv.Close()
	})
	return m
}

func (m *mockE2BServer) killAll() {
	m.mu.Lock()
	var sbs []*mockSandbox
	for _, sb := range m.sandboxes {
		sbs = append(sbs, sb)
	}
	m.mu.Unlock()
	for _, sb := range sbs {
		sb.killProcs()
	}
}

func (sb *mockSandbox) killProcs() {
	sb.mu.Lock()
	var procs []*mockProc
	for _, pr := range sb.procs {
		procs = append(procs, pr)
	}
	sb.procs = map[uint32]*mockProc{}
	sb.mu.Unlock()
	for _, pr := range procs {
		if pr.pty != nil {
			pr.pty.Close()
		}
		if pr.pgid > 0 {
			_ = syscall.Kill(-pr.pgid, syscall.SIGKILL)
		}
		if pr.cmd != nil && pr.cmd.Process != nil {
			_ = pr.cmd.Process.Kill()
		}
		<-pr.done
	}
}

func (m *mockE2BServer) restartSandbox(sid string) error {
	m.mu.Lock()
	sb := m.sandboxes[sid]
	m.mu.Unlock()
	if sb == nil {
		return errors.New("sandbox not found")
	}
	sb.killProcs()
	return nil
}

func (sb *mockSandbox) rewritePath(p string) string {
	if p == "/tmp/.mochy-execenv" {
		return sb.recDir
	}
	if rest, ok := strings.CutPrefix(p, "/tmp/.mochy-execenv/"); ok {
		return filepath.Join(sb.recDir, filepath.FromSlash(rest))
	}
	return p
}

func (sb *mockSandbox) rewriteArg(a string) string {
	return strings.ReplaceAll(a, "/tmp/.mochy-execenv", sb.recDir)
}

func (m *mockE2BServer) handleControl(w http.ResponseWriter, r *http.Request) {
	if m.down.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":503,"message":"control plane unavailable"}`))
		return
	}
	if r.Header.Get("X-API-Key") != m.apiKey {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":401,"message":"invalid api key"}`))
		return
	}
	p := r.URL.Path
	switch {
	case r.Method == http.MethodPost && (p == "/v2/sandboxes" || p == "/sandboxes"):
		m.handleCreate(w, r)
	case r.Method == http.MethodGet && p == "/v2/sandboxes":
		m.handleList(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/sandboxes/"):
		m.handleGet(w, strings.TrimPrefix(p, "/sandboxes/"))
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/pause") && strings.HasPrefix(p, "/sandboxes/"):
		sid := strings.TrimSuffix(strings.TrimPrefix(p, "/sandboxes/"), "/pause")
		m.handlePause(w, sid)
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/connect") && (strings.HasPrefix(p, "/v2/sandboxes/") || strings.HasPrefix(p, "/sandboxes/")):
		sid := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(p, "/v2/sandboxes/"), "/sandboxes/"), "/connect")
		m.handleConnect(w, r, sid)
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/timeout") && strings.HasPrefix(p, "/sandboxes/"):
		sid := strings.TrimSuffix(strings.TrimPrefix(p, "/sandboxes/"), "/timeout")
		m.handleTimeout(w, r, sid)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/sandboxes/"):
		m.handleDelete(w, strings.TrimPrefix(p, "/sandboxes/"))
	default:
		http.NotFound(w, r)
	}
}

func (m *mockE2BServer) handleCreate(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var reqMap map[string]any
	_ = json.Unmarshal(raw, &reqMap)
	var req struct {
		TemplateID string            `json:"templateID"`
		Timeout    int               `json:"timeout"`
		Metadata   map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	idem := r.Header.Get("Idempotency-Key")

	m.mu.Lock()
	m.createReqs = append(m.createReqs, reqMap)
	if idem != "" {
		if existingID, ok := m.idem[idem]; ok {
			if sb, ok := m.sandboxes[existingID]; ok {
				m.mu.Unlock()
				writeJSON(w, http.StatusCreated, sb.sandboxResp())
				return
			}
		}
	}
	m.seq++
	sid := fmt.Sprintf("sbx-%04d-abcdef12", m.seq)
	sbDir := filepath.Join(m.baseDir, sid)
	homeDir := filepath.Join(sbDir, "home")
	recDir := filepath.Join(sbDir, "rec")
	_ = os.MkdirAll(homeDir, 0o755)
	_ = os.MkdirAll(recDir, 0o755)
	if realHome, err := filepath.EvalSymlinks(homeDir); err == nil {
		homeDir = realHome
	}
	if realRec, err := filepath.EvalSymlinks(recDir); err == nil {
		recDir = realRec
	}
	now := m.now()
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 300
	}
	meta := map[string]string{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	tok := "tok-" + sid
	if m.emptyToken.Load() {
		tok = ""
	}
	sb := &mockSandbox{
		id:         sid,
		templateID: req.TemplateID,
		token:      tok,
		state:      "running",
		startedAt:  now.Format(time.RFC3339Nano),
		endAt:      now.Add(time.Duration(timeout) * time.Second).Format(time.RFC3339Nano),
		metadata:   meta,
		homeDir:    homeDir,
		recDir:     recDir,
		procs:      map[uint32]*mockProc{},
	}
	m.sandboxes[sid] = sb
	if idem != "" {
		m.idem[idem] = sid
	}
	m.mu.Unlock()
	writeJSON(w, http.StatusCreated, sb.sandboxResp())
}

func (sb *mockSandbox) sandboxResp() map[string]any {
	return map[string]any{
		"sandboxID":       sb.id,
		"templateID":      sb.templateID,
		"alias":           sb.templateID,
		"envdVersion":     "0.5.7",
		"envdAccessToken": sb.token,
		"domain":          "e2b.local",
	}
}

func (sb *mockSandbox) listedObj() map[string]any {
	return map[string]any{
		"sandboxID":   sb.id,
		"templateID":  sb.templateID,
		"alias":       sb.templateID,
		"startedAt":   sb.startedAt,
		"endAt":       sb.endAt,
		"metadata":    sb.metadata,
		"state":       sb.state,
		"envdVersion": "0.5.7",
	}
}

func (sb *mockSandbox) detailObj() map[string]any {
	obj := sb.listedObj()
	obj["envdAccessToken"] = sb.token
	obj["domain"] = "e2b.local"
	return obj
}

func (m *mockE2BServer) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	wantStates := map[string]bool{}
	if st := q.Get("state"); st != "" {
		for s := range strings.SplitSeq(st, ",") {
			wantStates[strings.TrimSpace(s)] = true
		}
	}
	wantMeta := map[string]string{}
	if rawMeta := q.Get("metadata"); rawMeta != "" {
		if parsed, err := url.ParseQuery(rawMeta); err == nil {
			for k, vs := range parsed {
				if len(vs) > 0 {
					wantMeta[k] = vs[0]
				}
			}
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	if m.pageSize > 0 && m.pageSize < limit {
		limit = m.pageSize
	}
	offset, _ := strconv.Atoi(q.Get("nextToken"))

	m.mu.Lock()
	var ids []string
	for id := range m.sandboxes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var matched []map[string]any
	for _, id := range ids {
		sb := m.sandboxes[id]
		if len(wantStates) > 0 && !wantStates[sb.state] {
			continue
		}
		ok := true
		for k, v := range wantMeta {
			if sb.metadata[k] != v {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, sb.listedObj())
		}
	}
	m.mu.Unlock()

	if offset > len(matched) {
		offset = len(matched)
	}
	end := min(offset+limit, len(matched))
	page := matched[offset:end]
	if end < len(matched) {
		w.Header().Set("X-Next-Token", strconv.Itoa(end))
	}
	if page == nil {
		page = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, page)
}

func (m *mockE2BServer) handleGet(w http.ResponseWriter, sid string) {
	m.mu.Lock()
	sb := m.sandboxes[sid]
	m.mu.Unlock()
	if sb == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "sandbox not found"})
		return
	}
	writeJSON(w, http.StatusOK, sb.detailObj())
}

func (m *mockE2BServer) handlePause(w http.ResponseWriter, sid string) {
	m.mu.Lock()
	sb := m.sandboxes[sid]
	if sb == nil {
		m.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "sandbox not found"})
		return
	}
	if sb.state == "paused" {
		m.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]any{"code": 409, "message": "sandbox is already paused"})
		return
	}
	sb.state = "paused"
	m.mu.Unlock()
	sb.killProcs()
	w.WriteHeader(http.StatusNoContent)
}

func (m *mockE2BServer) handleConnect(w http.ResponseWriter, r *http.Request, sid string) {
	raw, _ := io.ReadAll(r.Body)
	var reqMap map[string]any
	_ = json.Unmarshal(raw, &reqMap)
	var req struct {
		Timeout int  `json:"timeout"`
		Memory  bool `json:"memory"`
	}
	_ = json.Unmarshal(raw, &req)

	m.mu.Lock()
	m.connectReqs = append(m.connectReqs, reqMap)
	sb := m.sandboxes[sid]
	if sb == nil {
		m.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "sandbox not found"})
		return
	}
	if req.Memory && m.unresponsiveOnce[sid] {
		delete(m.unresponsiveOnce, sid)
		m.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":       409,
			"error_code": "sandbox_snapshot_guest_agent_unresponsive",
			"message":    "guest agent unresponsive",
		})
		return
	}
	wasPaused := sb.state == "paused"
	sb.state = "running"
	if req.Timeout > 0 {
		sb.endAt = m.now().Add(time.Duration(req.Timeout) * time.Second).Format(time.RFC3339Nano)
	}
	resp := sb.sandboxResp()
	m.mu.Unlock()
	status := http.StatusOK
	if wasPaused {
		status = http.StatusCreated
	}
	writeJSON(w, status, resp)
}

func (m *mockE2BServer) handleTimeout(w http.ResponseWriter, r *http.Request, sid string) {
	if m.failTimeout.Load() {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"code":500,"message":"timeout backend error"}`))
		return
	}
	var req struct {
		Timeout int `json:"timeout"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	sb := m.sandboxes[sid]
	if sb == nil {
		m.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "sandbox not found"})
		return
	}
	m.timeoutCalls++
	sb.endAt = m.now().Add(time.Duration(req.Timeout) * time.Second).Format(time.RFC3339Nano)
	cb := m.onTimeout
	m.mu.Unlock()
	if cb != nil {
		cb(sid)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *mockE2BServer) handleDelete(w http.ResponseWriter, sid string) {
	m.mu.Lock()
	sb := m.sandboxes[sid]
	delete(m.sandboxes, sid)
	for k, v := range m.idem {
		if v == sid {
			delete(m.idem, k)
		}
	}
	m.mu.Unlock()
	if sb == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 404, "message": "sandbox not found"})
		return
	}
	sb.killProcs()
	_ = os.RemoveAll(filepath.Dir(sb.homeDir))
	w.WriteHeader(http.StatusNoContent)
}

func (m *mockE2BServer) handleEnvd(w http.ResponseWriter, r *http.Request) {
	if m.down.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"unavailable","message":"envd unreachable"}`))
		return
	}
	if m.force502.Load() {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("Bad Gateway: sandbox port closed"))
		return
	}
	sid := r.Header.Get("E2b-Sandbox-Id")
	m.mu.Lock()
	m.lastEnvdHeaders = r.Header.Clone()
	sb := m.sandboxes[sid]
	m.mu.Unlock()
	if sb == nil {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("sandbox not found"))
		return
	}
	if sb.state != "running" {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("sandbox is paused"))
		return
	}
	if r.Header.Get("X-Access-Token") != sb.token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/health":
		w.WriteHeader(http.StatusNoContent)
	case "/files":
		if r.Method == http.MethodGet {
			m.handleEnvdGetFile(w, r, sb)
		} else {
			m.handleEnvdPostFile(w, r, sb)
		}
	case "/filesystem.Filesystem/Stat":
		m.handleEnvdStat(w, r, sb)
	case "/filesystem.Filesystem/ListDir":
		m.handleEnvdListDir(w, r, sb)
	case "/filesystem.Filesystem/Remove":
		m.handleEnvdRemove(w, r, sb)
	case "/process.Process/Start":
		m.handleEnvdStart(w, r, sb)
	case "/process.Process/SendInput":
		m.handleEnvdSendInput(w, r, sb)
	case "/process.Process/CloseStdin":
		m.handleEnvdCloseStdin(w, r, sb)
	case "/process.Process/SendSignal":
		m.handleEnvdSendSignal(w, r, sb)
	case "/process.Process/Update":
		m.handleEnvdUpdate(w, r, sb)
	default:
		http.NotFound(w, r)
	}
}

func (m *mockE2BServer) handleEnvdGetFile(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	m.fileGetCalls.Add(1)
	p := sb.rewritePath(r.URL.Query().Get("path"))
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

func (m *mockE2BServer) handleEnvdPostFile(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	p := sb.rewritePath(r.URL.Query().Get("path"))
	var data []byte
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		mr, err := r.MultipartReader()
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		part, err := mr.NextPart()
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, err = io.ReadAll(part)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	} else {
		var err error
		data, err = io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, []map[string]any{{"path": p, "name": filepath.Base(p), "type": "file"}})
}

func (m *mockE2BServer) handleEnvdStat(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	p := sb.rewritePath(req.Path)
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "internal", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": mockEntryInfo(p, fi)})
}

func (m *mockE2BServer) handleEnvdListDir(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	p := sb.rewritePath(req.Path)
	ents, err := os.ReadDir(p)
	if errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "invalid_argument", "message": err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(ents))
	for _, e := range ents {
		full := filepath.Join(p, e.Name())
		if fi, serr := os.Lstat(full); serr == nil {
			out = append(out, mockEntryInfo(full, fi))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

func (m *mockE2BServer) handleEnvdRemove(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Path string `json:"path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	p := sb.rewritePath(req.Path)
	if err := os.Remove(p); errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "failed_precondition", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func mockEntryInfo(p string, fi fs.FileInfo) map[string]any {
	typ := "FILE_TYPE_FILE"
	isSym := fi.Mode()&fs.ModeSymlink != 0
	target := ""
	if isSym {
		typ = "FILE_TYPE_SYMLINK"
		target, _ = os.Readlink(p)
	} else if fi.IsDir() {
		typ = "FILE_TYPE_DIRECTORY"
	}
	mode := uint32(fi.Mode().Perm())
	if fi.Mode()&fs.ModeSetuid != 0 {
		mode |= 0o4000
	}
	if fi.Mode()&fs.ModeSetgid != 0 {
		mode |= 0o2000
	}
	if fi.Mode()&fs.ModeSticky != 0 {
		mode |= 0o1000
	}
	return map[string]any{
		"name":          fi.Name(),
		"type":          typ,
		"path":          p,
		"size":          strconv.FormatInt(fi.Size(), 10), // proto3 int64 string encoding!
		"mode":          mode,
		"modifiedTime":  fi.ModTime().UTC().Format(time.RFC3339Nano),
		"symlinkTarget": target,
		"isSymlink":     isSym,
	}
}

func (m *mockE2BServer) handleEnvdStart(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var hdr [5]byte
	if _, err := io.ReadFull(r.Body, hdr[:]); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	raw := make([]byte, n)
	if _, err := io.ReadFull(r.Body, raw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var req struct {
		Process struct {
			Cmd  string            `json:"cmd"`
			Args []string          `json:"args"`
			Envs map[string]string `json:"envs"`
			Cwd  string            `json:"cwd"`
		} `json:"process"`
		PTY *struct {
			Size struct {
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			} `json:"size"`
		} `json:"pty"`
		Stdin bool `json:"stdin"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if m.earlyDialExit.Load() && len(req.Process.Args) > 0 && req.Process.Args[0] == "dial" {
		w.Header().Set("Content-Type", "application/connect+json")
		w.WriteHeader(http.StatusOK)
		return
	}

	cmdPath := sb.rewritePath(req.Process.Cmd)
	args := make([]string, len(req.Process.Args))
	for i, a := range req.Process.Args {
		args[i] = sb.rewriteArg(a)
	}
	cmd := exec.Command(cmdPath, args...)
	if req.Process.Cwd != "" {
		cmd.Dir = sb.rewritePath(req.Process.Cwd)
	} else {
		cmd.Dir = sb.homeDir
	}
	envMap := map[string]string{
		"PATH":  os.Getenv("PATH"),
		"HOME":  sb.homeDir,
		"SHELL": "/bin/sh",
	}
	for k, v := range req.Process.Envs {
		envMap[k] = v
	}
	for k, v := range envMap {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	w.Header().Set("Content-Type", "application/connect+json")
	flusher, _ := w.(http.Flusher)
	var writeMu sync.Mutex
	var streamClosed bool
	defer func() {
		writeMu.Lock()
		streamClosed = true
		writeMu.Unlock()
	}()
	sendFrame := func(flags byte, payload any) error {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if flags == 0x00 && m.gzipEvents.Load() {
			var gz bytes.Buffer
			gw := gzip.NewWriter(&gz)
			_, _ = gw.Write(b)
			_ = gw.Close()
			b = gz.Bytes()
			flags = 0x01
		}
		var fh [5]byte
		fh[0] = flags
		binary.BigEndian.PutUint32(fh[1:], uint32(len(b)))
		writeMu.Lock()
		defer writeMu.Unlock()
		if streamClosed {
			return io.ErrClosedPipe
		}
		if _, err := w.Write(fh[:]); err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	if req.PTY != nil {
		m.runMockPTY(r.Context(), sb, cmd, req.PTY.Size.Rows, req.PTY.Size.Cols, sendFrame)
		return
	}

	var stdinW io.WriteCloser
	if req.Stdin {
		var err error
		stdinW, err = cmd.StdinPipe()
		if err != nil {
			_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
			return
		}
	}
	stdoutR, err := cmd.StdoutPipe()
	if err != nil {
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
		return
	}
	stderrR, err := cmd.StderrPipe()
	if err != nil {
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "not_found", "message": err.Error()}})
		return
	}
	pid := uint32(cmd.Process.Pid)
	mp := &mockProc{pid: pid, cmd: cmd, pgid: cmd.Process.Pid, stdin: stdinW, done: make(chan struct{})}
	sb.mu.Lock()
	sb.procs[pid] = mp
	sb.mu.Unlock()

	_ = sendFrame(0x00, map[string]any{"event": map[string]any{"keepalive": map[string]any{}}})
	_ = sendFrame(0x00, map[string]any{"event": map[string]any{"start": map[string]any{"pid": pid}}})

	var ioWg sync.WaitGroup
	ioWg.Add(2)
	pump := func(src io.Reader, field string) {
		defer ioWg.Done()
		buf := make([]byte, 16<<10)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				_ = sendFrame(0x00, map[string]any{
					"event": map[string]any{"data": map[string]any{field: base64.StdEncoding.EncodeToString(buf[:n])}},
				})
			}
			if rerr != nil {
				return
			}
		}
	}
	go pump(stdoutR, "stdout")
	go pump(stderrR, "stderr")

	go func() {
		ioWg.Wait()
		mp.exitErr = cmd.Wait()
		sb.mu.Lock()
		delete(sb.procs, pid)
		sb.mu.Unlock()
		close(mp.done)
	}()

	select {
	case <-mp.done:
		code := 0
		if mp.exitErr != nil {
			var ee *exec.ExitError
			if errors.As(mp.exitErr, &ee) {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		_ = sendFrame(0x00, map[string]any{"event": map[string]any{"end": map[string]any{"exitCode": code, "exited": true}}})
		_ = sendFrame(0x02, map[string]any{})
	case <-r.Context().Done():
		// Detached: client closed stream, child keeps running in sandbox!
	}
}

func (m *mockE2BServer) runMockPTY(ctx context.Context, sb *mockSandbox, cmd *exec.Cmd, rows, cols uint16, sendFrame func(byte, any) error) {
	master, slavePath, err := openMockPTY()
	if err != nil {
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
		return
	}
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
		return
	}
	if rows > 0 && cols > 0 {
		_ = setPTYSize(master, rows, cols)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		slave.Close()
		master.Close()
		_ = sendFrame(0x02, map[string]any{"error": map[string]any{"code": "internal", "message": err.Error()}})
		return
	}
	slave.Close()
	pid := uint32(cmd.Process.Pid)
	mp := &mockProc{pid: pid, cmd: cmd, pgid: cmd.Process.Pid, pty: master, done: make(chan struct{})}
	sb.mu.Lock()
	sb.procs[pid] = mp
	sb.mu.Unlock()

	_ = sendFrame(0x00, map[string]any{"event": map[string]any{"start": map[string]any{"pid": pid}}})

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 8<<10)
		for {
			n, rerr := master.Read(buf)
			if n > 0 {
				_ = sendFrame(0x00, map[string]any{
					"event": map[string]any{"data": map[string]any{"pty": base64.StdEncoding.EncodeToString(buf[:n])}},
				})
			}
			if rerr != nil {
				return
			}
		}
	}()

	go func() {
		mp.exitErr = cmd.Wait()
		master.Close()
		<-readDone
		sb.mu.Lock()
		delete(sb.procs, pid)
		sb.mu.Unlock()
		close(mp.done)
	}()

	select {
	case <-mp.done:
		code := 0
		if mp.exitErr != nil {
			var ee *exec.ExitError
			if errors.As(mp.exitErr, &ee) {
				code = ee.ExitCode()
			} else {
				code = 1
			}
		}
		_ = sendFrame(0x00, map[string]any{"event": map[string]any{"end": map[string]any{"exitCode": code, "exited": true}}})
		_ = sendFrame(0x02, map[string]any{})
	case <-ctx.Done():
	}
}

func (m *mockE2BServer) handleEnvdSendInput(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Process struct {
			PID uint32 `json:"pid"`
		} `json:"process"`
		Input struct {
			Stdin string `json:"stdin"`
			PTY   string `json:"pty"`
		} `json:"input"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	sb.mu.Lock()
	mp := sb.procs[req.Process.PID]
	sb.mu.Unlock()
	if mp == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "message": "process gone"})
		return
	}
	if req.Input.Stdin != "" && mp.stdin != nil {
		b, _ := base64.StdEncoding.DecodeString(req.Input.Stdin)
		_, _ = mp.stdin.Write(b)
	}
	if req.Input.PTY != "" && mp.pty != nil {
		b, _ := base64.StdEncoding.DecodeString(req.Input.PTY)
		_, _ = mp.pty.Write(b)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (m *mockE2BServer) handleEnvdCloseStdin(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Process struct {
			PID uint32 `json:"pid"`
		} `json:"process"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	sb.mu.Lock()
	mp := sb.procs[req.Process.PID]
	sb.mu.Unlock()
	if mp != nil && mp.stdin != nil {
		_ = mp.stdin.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (m *mockE2BServer) handleEnvdSendSignal(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Process struct {
			PID uint32 `json:"pid"`
		} `json:"process"`
		Signal string `json:"signal"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	sb.mu.Lock()
	mp := sb.procs[req.Process.PID]
	sb.mu.Unlock()
	if mp != nil && mp.pgid > 0 {
		sig := syscall.SIGTERM
		if req.Signal == "SIGNAL_SIGKILL" {
			sig = syscall.SIGKILL
		}
		_ = syscall.Kill(-mp.pgid, sig)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (m *mockE2BServer) handleEnvdUpdate(w http.ResponseWriter, r *http.Request, sb *mockSandbox) {
	var req struct {
		Process struct {
			PID uint32 `json:"pid"`
		} `json:"process"`
		PTY struct {
			Size struct {
				Cols uint16 `json:"cols"`
				Rows uint16 `json:"rows"`
			} `json:"size"`
		} `json:"pty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	sb.mu.Lock()
	mp := sb.procs[req.Process.PID]
	sb.mu.Unlock()
	if mp != nil && mp.pty != nil {
		_ = setPTYSize(mp.pty, req.PTY.Size.Rows, req.PTY.Size.Cols)
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var (
	builtHelperOnce sync.Once
	builtHelperDir  string
	builtHelperErr  error
)

// ensureTestHelperDir builds cmd/sandbox-helper once per test binary for the
// current host OS/arch so mock E2B sandboxes run the real helper binary.
func ensureTestHelperDir(t *testing.T) string {
	t.Helper()
	builtHelperOnce.Do(func() {
		dir, err := os.MkdirTemp("", "mochy-e2b-helper-*")
		if err != nil {
			builtHelperErr = err
			return
		}
		arch := runtime.GOARCH
		if arch != "arm64" {
			arch = "amd64"
		}
		out := filepath.Join(dir, "sandbox-helper."+arch)
		cmd := exec.Command("go", "build", "-o", out, "github.com/mochyai/mochy/cmd/sandbox-helper")
		if b, err := cmd.CombinedOutput(); err != nil {
			builtHelperErr = fmt.Errorf("build sandbox-helper: %v: %s", err, b)
			return
		}
		builtHelperDir = dir
	})
	if builtHelperErr != nil {
		t.Fatal(builtHelperErr)
	}
	return builtHelperDir
}
