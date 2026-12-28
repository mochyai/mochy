package e2b

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
)

const (
	maxControlBodyBytes = 4 << 20
	errCodeUnresponsive = "sandbox_snapshot_guest_agent_unresponsive"
	errCodeIdemInProg   = "idempotency_in_progress"
)

type apiError struct {
	Status    int    `json:"code"`
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

func (e *apiError) Error() string {
	if e.ErrorCode != "" && e.Message != "" {
		return fmt.Sprintf("e2b api %d (%s): %s", e.Status, e.ErrorCode, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("e2b api %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("e2b api %d", e.Status)
}

type sandboxNetworkConfig struct {
	AllowPublicTraffic   *bool    `json:"allowPublicTraffic,omitempty"`
	ExposeLocalhostPorts bool     `json:"exposeLocalhostPorts,omitempty"`
	DenyOut              []string `json:"denyOut,omitempty"`
	AllowOut             []string `json:"allowOut,omitempty"`
	DNSServers           []string `json:"dnsServers,omitempty"`
}

type createSandboxRequest struct {
	TemplateID             string                `json:"templateID"`
	Timeout                int                   `json:"timeout,omitempty"`
	Secure                 bool                  `json:"secure,omitempty"`
	AutoPause              bool                  `json:"autoPause"`
	AutoPauseMemory        bool                  `json:"autoPauseMemory"`
	PausedRetentionSeconds int64                 `json:"pausedRetentionSeconds,omitempty"`
	CPUCount               int                   `json:"cpuCount,omitempty"`
	MemoryMB               int                   `json:"memoryMB,omitempty"`
	AllowInternetAccess    *bool                 `json:"allow_internet_access,omitempty"`
	Network                *sandboxNetworkConfig `json:"network,omitempty"`
	Metadata               map[string]string     `json:"metadata,omitempty"`
	EnvVars                map[string]string     `json:"envVars,omitempty"`
}

type sandboxResponse struct {
	SandboxID          string `json:"sandboxID"`
	TemplateID         string `json:"templateID"`
	Alias              string `json:"alias"`
	ClientID           string `json:"clientID"`
	EnvdVersion        string `json:"envdVersion"`
	EnvdAccessToken    string `json:"envdAccessToken"`
	TrafficAccessToken string `json:"trafficAccessToken"`
	Domain             string `json:"domain"`
	CPUCount           int    `json:"cpuCount"`
	MemoryMB           int    `json:"memoryMB"`
}

type listedSandbox struct {
	SandboxID              string            `json:"sandboxID"`
	TemplateID             string            `json:"templateID"`
	Alias                  string            `json:"alias"`
	StartedAt              string            `json:"startedAt"`
	EndAt                  string            `json:"endAt"`
	CPUCount               int               `json:"cpuCount"`
	MemoryMB               int               `json:"memoryMB"`
	DiskSizeMB             int               `json:"diskSizeMB"`
	Metadata               map[string]string `json:"metadata"`
	State                  string            `json:"state"`
	EnvdVersion            string            `json:"envdVersion"`
	EnvdUnresponsiveAtPaus bool              `json:"envdUnresponsiveAtPause"`
	PausedRetentionSeconds int64             `json:"pausedRetentionSeconds"`
	ExpiresAt              string            `json:"expiresAt"`
}

type sandboxDetail struct {
	listedSandbox
	EnvdAccessToken     string                `json:"envdAccessToken"`
	Domain              string                `json:"domain"`
	AllowInternetAccess *bool                 `json:"allowInternetAccess"`
	Network             *sandboxNetworkConfig `json:"network"`
	PauseMode           string                `json:"pauseMode"`
}

type pauseSandboxRequest struct {
	Memory              bool `json:"memory"`
	RequireHealthyGuest bool `json:"requireHealthyGuest"`
}

type connectSandboxRequest struct {
	Timeout  int  `json:"timeout"`
	Memory   bool `json:"memory"`
	CPUCount int  `json:"cpuCount,omitempty"`
	MemoryMB int  `json:"memoryMB,omitempty"`
}

type timeoutSandboxRequest struct {
	Timeout int `json:"timeout"`
}

func (p *Provider) doControl(ctx context.Context, method, reqPath string, headers map[string]string, body any, out any) (http.Header, error) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("e2b: marshal %s %s: %w", method, reqPath, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.cfg.apiBaseURL()+reqPath, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", p.cfg.APIKey.Reveal())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, classifyTransportErr(ctx, err)
	}
	defer resp.Body.Close()

	respBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, maxControlBodyBytes))
	if rerr != nil {
		return nil, classifyTransportErr(ctx, rerr)
	}
	if resp.StatusCode >= 400 {
		ae := decodeAPIError(resp.StatusCode, respBytes)
		return resp.Header, classifyAPIError(ae)
	}
	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return resp.Header, fmt.Errorf("e2b: decode %s %s: %w", method, reqPath, err)
		}
	}
	return resp.Header, nil
}

func decodeAPIError(status int, raw []byte) *apiError {
	ae := &apiError{Status: status}
	if err := json.Unmarshal(raw, ae); err != nil || (ae.Message == "" && ae.ErrorCode == "") {
		ae.Message = strings.TrimSpace(string(raw))
	}
	ae.Status = status
	return ae
}

func classifyAPIError(ae *apiError) error {
	switch ae.Status {
	case http.StatusNotFound:
		return fmt.Errorf("%w: %w", execenv.ErrNotFound, ae)
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("%w: %w", execenv.ErrUnavailable, ae)
	default:
		return ae
	}
}

func classifyTransportErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ne net.Error
	var op *net.OpError
	if errors.As(err, &ne) || errors.As(err, &op) {
		return fmt.Errorf("%w: %v", execenv.ErrUnavailable, err)
	}
	return fmt.Errorf("%w: %v", execenv.ErrUnavailable, err)
}

func (p *Provider) createSandbox(ctx context.Context, req createSandboxRequest, idempotencyKey string) (sandboxResponse, error) {
	ep := "/v2/sandboxes"
	if p.cfg.LegacyAPI {
		ep = "/sandboxes"
	}
	var hdrs map[string]string
	if idempotencyKey != "" {
		hdrs = map[string]string{"Idempotency-Key": idempotencyKey}
	}
	var out sandboxResponse
	_, err := p.doControl(ctx, http.MethodPost, ep, hdrs, req, &out)
	if err != nil {
		return out, err
	}
	if err := p.requireAccessToken(out.SandboxID, out.EnvdAccessToken); err != nil {
		return sandboxResponse{}, err
	}
	return out, nil
}

func (p *Provider) requireAccessToken(sandboxID, token string) error {
	if p.cfg.LegacyAPI {
		return nil
	}
	if strings.TrimSpace(token) == "" {
		return fmt.Errorf("e2b: sandbox %s returned empty envdAccessToken (set legacy_api: true only for legacy E2B clusters without per-sandbox auth)", sandboxID)
	}
	return nil
}

func encodeMetadataQuery(meta map[string]string) string {
	if len(meta) == 0 {
		return ""
	}
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(meta[k]))
	}
	return strings.Join(parts, "&")
}

func (p *Provider) listSandboxes(ctx context.Context, metadata map[string]string, states []string, limit int) ([]listedSandbox, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var all []listedSandbox
	nextToken := ""
	for range 50 {
		q := url.Values{}
		if m := encodeMetadataQuery(metadata); m != "" {
			q.Set("metadata", m)
		}
		if len(states) > 0 {
			q.Set("state", strings.Join(states, ","))
		}
		q.Set("limit", strconv.Itoa(limit))
		if nextToken != "" {
			q.Set("nextToken", nextToken)
		}
		var batch []listedSandbox
		hdrs, err := p.doControl(ctx, http.MethodGet, "/v2/sandboxes?"+q.Encode(), nil, nil, &batch)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		nextToken = strings.TrimSpace(hdrs.Get("X-Next-Token"))
		if nextToken == "" {
			break
		}
	}
	return all, nil
}

func (p *Provider) getSandbox(ctx context.Context, sandboxID string) (sandboxDetail, error) {
	var out sandboxDetail
	_, err := p.doControl(ctx, http.MethodGet, "/sandboxes/"+url.PathEscape(sandboxID), nil, nil, &out)
	if err != nil {
		return out, err
	}
	if out.State == "running" {
		if err := p.requireAccessToken(out.SandboxID, out.EnvdAccessToken); err != nil {
			return sandboxDetail{}, err
		}
	}
	return out, nil
}

func (p *Provider) pauseSandbox(ctx context.Context, sandboxID string) error {
	_, err := p.doControl(ctx, http.MethodPost, "/sandboxes/"+url.PathEscape(sandboxID)+"/pause", nil,
		pauseSandboxRequest{Memory: true, RequireHealthyGuest: false}, nil)
	if err == nil {
		return nil
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict {
		detail, gerr := p.getSandbox(ctx, sandboxID)
		if gerr == nil && detail.State == "paused" {
			return nil
		}
	}
	return err
}

func (p *Provider) connectSandbox(ctx context.Context, sandboxID string, timeoutSec int, cpuCount, memoryMB int) (sandboxResponse, bool, error) {
	ep := "/v2/sandboxes/" + url.PathEscape(sandboxID) + "/connect"
	if p.cfg.LegacyAPI {
		ep = "/sandboxes/" + url.PathEscape(sandboxID) + "/connect"
	}
	req := connectSandboxRequest{
		Timeout:  timeoutSec,
		Memory:   true,
		CPUCount: cpuCount,
		MemoryMB: memoryMB,
	}
	var out sandboxResponse
	_, err := p.doControl(ctx, http.MethodPost, ep, nil, req, &out)
	if err == nil {
		if terr := p.requireAccessToken(out.SandboxID, out.EnvdAccessToken); terr != nil {
			return sandboxResponse{}, false, terr
		}
		return out, false, nil
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict && ae.ErrorCode == errCodeUnresponsive {
		p.log.WarnContext(ctx, "e2b: paused sandbox guest agent unresponsive; falling back to disk-only cold resume", "sandbox", sandboxID)
		req.Memory = false
		if _, err2 := p.doControl(ctx, http.MethodPost, ep, nil, req, &out); err2 != nil {
			return sandboxResponse{}, true, err2
		}
		if terr := p.requireAccessToken(out.SandboxID, out.EnvdAccessToken); terr != nil {
			return sandboxResponse{}, true, terr
		}
		return out, true, nil
	}
	return sandboxResponse{}, false, err
}

func (p *Provider) extendTimeout(ctx context.Context, sandboxID string, timeoutSec int) error {
	_, err := p.doControl(ctx, http.MethodPost, "/sandboxes/"+url.PathEscape(sandboxID)+"/timeout", nil,
		timeoutSandboxRequest{Timeout: timeoutSec}, nil)
	return err
}

func (p *Provider) deleteSandbox(ctx context.Context, sandboxID string) error {
	_, err := p.doControl(ctx, http.MethodDelete, "/sandboxes/"+url.PathEscape(sandboxID), nil, nil, nil)
	if errors.Is(err, execenv.ErrNotFound) {
		return nil
	}
	return err
}
