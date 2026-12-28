package e2b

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
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
)

const (
	envdPortHeader   = "49983"
	maxEnvdFrameSize = 16 << 20
	maxConnectBody   = 16 << 20
)

// sandboxConn caches the connection parameters needed to talk to one sandbox's
// envd daemon without calling the control plane on every operation.
type sandboxConn struct {
	sandboxID   string
	accessToken string
	domain      string
	envdVersion string
	endAt       time.Time
	lastRefresh time.Time
}

// protoInt64 decodes proto3 JSON int64 values encoded either as strings ("123")
// or JSON numbers (123).
type protoInt64 int64

func (n *protoInt64) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*n = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			*n = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return err
		}
		*n = protoInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*n = protoInt64(v)
	return nil
}

type connectError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *connectError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("envd %s: %s", e.Code, e.Message)
	}
	return "envd " + e.Code
}

type envdEntryInfo struct {
	Name          string     `json:"name"`
	Type          string     `json:"type"`
	Path          string     `json:"path"`
	Size          protoInt64 `json:"size"`
	Mode          uint32     `json:"mode"`
	Permissions   string     `json:"permissions"`
	Owner         string     `json:"owner"`
	Group         string     `json:"group"`
	ModifiedTime  string     `json:"modifiedTime"`
	SymlinkTarget string     `json:"symlinkTarget"`
	IsSymlink     bool       `json:"isSymlink"`
}

func (e envdEntryInfo) modTime() time.Time {
	if e.ModifiedTime == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, e.ModifiedTime)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (e envdEntryInfo) fileMode() fs.FileMode {
	mode := fs.FileMode(e.Mode & 0o777)
	if e.Mode&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if e.Mode&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if e.Mode&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	switch {
	case e.IsSymlink || e.Type == "FILE_TYPE_SYMLINK":
		mode |= fs.ModeSymlink
	case e.Type == "FILE_TYPE_DIRECTORY":
		mode |= fs.ModeDir
	}
	return mode
}

type envdProcessConfig struct {
	Cmd  string            `json:"cmd"`
	Args []string          `json:"args,omitempty"`
	Envs map[string]string `json:"envs,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
}

type envdPTYSize struct {
	Cols uint32 `json:"cols"`
	Rows uint32 `json:"rows"`
}

type envdPTY struct {
	Size envdPTYSize `json:"size"`
}

type envdStartReq struct {
	Process envdProcessConfig `json:"process"`
	PTY     *envdPTY          `json:"pty,omitempty"`
	Tag     string            `json:"tag,omitempty"`
	Stdin   bool              `json:"stdin"`
}

type envdProcessSelector struct {
	PID uint32 `json:"pid"`
}

type envdProcessInput struct {
	Stdin string `json:"stdin,omitempty"`
	PTY   string `json:"pty,omitempty"`
}

type envdSendInputReq struct {
	Process envdProcessSelector `json:"process"`
	Input   envdProcessInput    `json:"input"`
}

type envdProcessEvent struct {
	Start *struct {
		PID uint32 `json:"pid"`
	} `json:"start,omitempty"`
	Data *struct {
		Stdout string `json:"stdout,omitempty"`
		Stderr string `json:"stderr,omitempty"`
		PTY    string `json:"pty,omitempty"`
	} `json:"data,omitempty"`
	End *struct {
		ExitCode int    `json:"exitCode"`
		Exited   bool   `json:"exited"`
		Status   string `json:"status,omitempty"`
		Error    string `json:"error,omitempty"`
	} `json:"end,omitempty"`
	Keepalive *struct{} `json:"keepalive,omitempty"`
}

type envdStreamEnvelope struct {
	Event *envdProcessEvent `json:"event,omitempty"`
}

type envdEndStreamResp struct {
	Error *connectError `json:"error,omitempty"`
}

func (p *Provider) effectiveUser(conn sandboxConn) string {
	if p.cfg.User != "" {
		return p.cfg.User
	}
	if envdNeedsLegacyUser(conn.envdVersion) {
		return "user"
	}
	return ""
}

func envdNeedsLegacyUser(ver string) bool {
	ver = strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if ver == "" {
		return false
	}
	parts := strings.Split(ver, ".")
	if len(parts) < 2 {
		return false
	}
	maj, err1 := strconv.Atoi(parts[0])
	minV, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return maj == 0 && minV < 4
}

func (p *Provider) setEnvdHeaders(req *http.Request, conn sandboxConn, includeAuth bool) {
	if conn.accessToken != "" {
		req.Header.Set("X-Access-Token", conn.accessToken)
	}
	req.Header.Set("E2b-Sandbox-Id", conn.sandboxID)
	req.Header.Set("E2b-Sandbox-Port", envdPortHeader)
	if includeAuth {
		if u := p.effectiveUser(conn); u != "" {
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u+":")))
		}
	}
}

func (p *Provider) envdUnary(ctx context.Context, conn sandboxConn, procedure string, reqBody, respBody any) error {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.envdBaseURL(conn.sandboxID, conn.domain)+procedure, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	p.setEnvdHeaders(req, conn, true)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return classifyTransportErr(ctx, err)
	}
	defer resp.Body.Close()

	body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxConnectBody))
	if rerr != nil {
		return classifyTransportErr(ctx, rerr)
	}
	if resp.StatusCode != http.StatusOK {
		return p.classifyEnvdHTTPError(ctx, conn.sandboxID, resp.StatusCode, body)
	}
	if respBody != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, respBody); err != nil {
			return fmt.Errorf("e2b: decode %s: %w", procedure, err)
		}
	}
	return nil
}

func (p *Provider) classifyEnvdHTTPError(ctx context.Context, sandboxID string, status int, body []byte) error {
	var ce connectError
	if json.Unmarshal(body, &ce) == nil && ce.Code != "" {
		return mapConnectError(&ce)
	}
	if status == http.StatusBadGateway {
		return p.disambiguate502(ctx, sandboxID)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		p.dropCachedConn(sandboxID)
		return fmt.Errorf("%w: envd auth %d", execenv.ErrUnavailable, status)
	}
	if status == http.StatusNotFound {
		return fs.ErrNotExist
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return fmt.Errorf("%w: envd status %d: %s", execenv.ErrUnavailable, status, strings.TrimSpace(string(body)))
	}
	return fmt.Errorf("e2b: envd status %d: %s", status, strings.TrimSpace(string(body)))
}

func (p *Provider) disambiguate502(ctx context.Context, sandboxID string) error {
	p.dropCachedConn(sandboxID)
	detail, err := p.getSandbox(ctx, sandboxID)
	if errors.Is(err, execenv.ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %v", execenv.ErrUnavailable, err)
	}
	if detail.State != "running" {
		return fmt.Errorf("%w: sandbox %s is %s", execenv.ErrUnavailable, sandboxID, detail.State)
	}
	return fmt.Errorf("%w: sandbox %s envd returned 502", execenv.ErrUnavailable, sandboxID)
}

func mapConnectError(ce *connectError) error {
	switch ce.Code {
	case "not_found":
		return fmt.Errorf("%w: %s", fs.ErrNotExist, ce.Message)
	case "unavailable", "resource_exhausted", "deadline_exceeded":
		return fmt.Errorf("%w: %s", execenv.ErrUnavailable, ce.Message)
	default:
		return ce
	}
}

// envdStream reads 5-byte big-endian Connect-RPC streaming frames from an
// envd process.Process/Start or Connect HTTP response.
type envdStream struct {
	resp *http.Response
}

func (s *envdStream) Close() error { return s.resp.Body.Close() }

func (s *envdStream) Next() (envdProcessEvent, error) {
	for {
		var hdr [5]byte
		if _, err := io.ReadFull(s.resp.Body, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return envdProcessEvent{}, io.EOF
			}
			return envdProcessEvent{}, err
		}
		flags := hdr[0]
		n := binary.BigEndian.Uint32(hdr[1:])
		if n > maxEnvdFrameSize {
			return envdProcessEvent{}, fmt.Errorf("e2b: connect frame %d exceeds limit", n)
		}
		payload := make([]byte, n)
		if n > 0 {
			if _, err := io.ReadFull(s.resp.Body, payload); err != nil {
				return envdProcessEvent{}, err
			}
		}
		if flags&0x01 != 0 {
			gr, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				return envdProcessEvent{}, fmt.Errorf("e2b: gzip frame header: %w", err)
			}
			decomp, derr := io.ReadAll(io.LimitReader(gr, maxEnvdFrameSize))
			_ = gr.Close()
			if derr != nil {
				return envdProcessEvent{}, fmt.Errorf("e2b: gzip frame body: %w", derr)
			}
			payload = decomp
		}
		if flags&0x02 != 0 {
			var endResp envdEndStreamResp
			if len(bytes.TrimSpace(payload)) > 0 {
				if err := json.Unmarshal(payload, &endResp); err != nil {
					return envdProcessEvent{}, fmt.Errorf("e2b: decode end stream: %w", err)
				}
			}
			if endResp.Error != nil {
				return envdProcessEvent{}, mapConnectError(endResp.Error)
			}
			return envdProcessEvent{}, io.EOF
		}
		var env envdStreamEnvelope
		if err := json.Unmarshal(payload, &env); err != nil {
			return envdProcessEvent{}, fmt.Errorf("e2b: decode stream event: %w", err)
		}
		if env.Event == nil || env.Event.Keepalive != nil {
			continue
		}
		return *env.Event, nil
	}
}

func (p *Provider) envdOpenStream(ctx context.Context, conn sandboxConn, procedure string, reqBody any) (*envdStream, error) {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	var frame bytes.Buffer
	var hdr [5]byte
	hdr[0] = 0x00
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(raw)))
	frame.Write(hdr[:])
	frame.Write(raw)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.envdBaseURL(conn.sandboxID, conn.domain)+procedure, &frame)
	if err != nil {
		return nil, err
	}
	p.setEnvdHeaders(req, conn, true)
	req.Header.Set("Content-Type", "application/connect+json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Connect-Accept-Encoding", "identity")
	req.Header.Set("Keepalive-Ping-Interval", "50")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, classifyTransportErr(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // best-effort error body snippet for classification
		resp.Body.Close()
		return nil, p.classifyEnvdHTTPError(ctx, conn.sandboxID, resp.StatusCode, body)
	}
	return &envdStream{resp: resp}, nil
}

func (p *Provider) envdReadFile(ctx context.Context, conn sandboxConn, filePath string) (io.ReadCloser, error) {
	q := url.Values{"path": {filePath}}
	if u := p.effectiveUser(conn); u != "" {
		q.Set("username", u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.envdBaseURL(conn.sandboxID, conn.domain)+"/files?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	p.setEnvdHeaders(req, conn, false)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, classifyTransportErr(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // best-effort error body snippet for classification
		resp.Body.Close()
		return nil, p.classifyEnvdHTTPError(ctx, conn.sandboxID, resp.StatusCode, body)
	}
	return resp.Body, nil
}

func (p *Provider) envdWriteFile(ctx context.Context, conn sandboxConn, filePath string, r io.Reader) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				pw.CloseWithError(fmt.Errorf("e2b: multipart upload panic: %v", rec))
			}
		}()
		part, err := mw.CreateFormFile("file", path.Base(filePath))
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		if r != nil {
			if _, err := io.Copy(part, r); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		if err := mw.Close(); err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.Close()
	}()
	q := url.Values{"path": {filePath}}
	if u := p.effectiveUser(conn); u != "" {
		q.Set("username", u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.envdBaseURL(conn.sandboxID, conn.domain)+"/files?"+q.Encode(), pr)
	if err != nil {
		_ = pr.Close()
		return err
	}
	p.setEnvdHeaders(req, conn, false)
	req.Header.Set("Content-Type", contentType)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		_ = pr.Close()
		return classifyTransportErr(ctx, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // best-effort error body snippet for classification
	if resp.StatusCode != http.StatusOK {
		return p.classifyEnvdHTTPError(ctx, conn.sandboxID, resp.StatusCode, respBytes)
	}
	return nil
}

func (p *Provider) envdStat(ctx context.Context, conn sandboxConn, filePath string) (envdEntryInfo, error) {
	var resp struct {
		Entry envdEntryInfo `json:"entry"`
	}
	if err := p.envdUnary(ctx, conn, "/filesystem.Filesystem/Stat", map[string]string{"path": filePath}, &resp); err != nil {
		return envdEntryInfo{}, err
	}
	return resp.Entry, nil
}

func (p *Provider) envdListDir(ctx context.Context, conn sandboxConn, dirPath string, depth uint32) ([]envdEntryInfo, error) {
	var resp struct {
		Entries []envdEntryInfo `json:"entries"`
	}
	if err := p.envdUnary(ctx, conn, "/filesystem.Filesystem/ListDir", map[string]any{"path": dirPath, "depth": depth}, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

func (p *Provider) envdSendInput(ctx context.Context, conn sandboxConn, pid uint32, stdin, pty []byte) error {
	in := envdProcessInput{}
	if len(stdin) > 0 {
		in.Stdin = base64.StdEncoding.EncodeToString(stdin)
	}
	if len(pty) > 0 {
		in.PTY = base64.StdEncoding.EncodeToString(pty)
	}
	return p.envdUnary(ctx, conn, "/process.Process/SendInput", envdSendInputReq{
		Process: envdProcessSelector{PID: pid},
		Input:   in,
	}, nil)
}

func (p *Provider) envdCloseStdin(ctx context.Context, conn sandboxConn, pid uint32) error {
	return p.envdUnary(ctx, conn, "/process.Process/CloseStdin", map[string]any{
		"process": envdProcessSelector{PID: pid},
	}, nil)
}

func (p *Provider) envdSendSignal(ctx context.Context, conn sandboxConn, pid uint32, signal string) error {
	return p.envdUnary(ctx, conn, "/process.Process/SendSignal", map[string]any{
		"process": envdProcessSelector{PID: pid},
		"signal":  signal,
	}, nil)
}

func (p *Provider) envdUpdatePTY(ctx context.Context, conn sandboxConn, pid uint32, cols, rows uint16) error {
	return p.envdUnary(ctx, conn, "/process.Process/Update", map[string]any{
		"process": envdProcessSelector{PID: pid},
		"pty":     envdPTY{Size: envdPTYSize{Cols: uint32(cols), Rows: uint32(rows)}},
	}, nil)
}
