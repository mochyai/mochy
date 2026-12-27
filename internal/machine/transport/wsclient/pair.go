package wsclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
)

const (
	defaultPairTTL     = 10 * time.Minute
	defaultPollEvery   = 2 * time.Second
	defaultHTTPTimeout = 30 * time.Second
)

// HTTPStatusError is a non-200 reply from the server.
type HTTPStatusError struct {
	Status int
	Msg    string
}

func (e *HTTPStatusError) Error() string {
	if e.Msg != "" {
		return fmt.Sprintf("%s (HTTP %d)", e.Msg, e.Status)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// Transient reports whether retrying the same request may succeed: network
// failures, server errors and rate limiting. Other statuses are answers.
func Transient(err error) bool {
	var se *HTTPStatusError
	if errors.As(err, &se) {
		return se.Status >= 500 || se.Status == http.StatusTooManyRequests
	}
	var syn *json.SyntaxError
	return !errors.As(err, &syn) // a garbled 200 body is not worth retrying
}

// StartedPair holds the in-memory state of a pairing started with the server.
type StartedPair struct {
	Server      string
	Key         ed25519.PrivateKey
	Fingerprint string
	Resp        proto.PairStartResponse
	TTL         time.Duration
}

func httpClientOrDefault(hc *http.Client) *http.Client {
	if hc != nil {
		return hc
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

// StartPair creates a fresh key pair, registers a pairing attempt with server,
// and returns the state needed to poll for confirmation and finalize.
func StartPair(ctx context.Context, hc *http.Client, server, clientVersion string) (*StartedPair, error) {
	server, err := NormalizeServer(server)
	if err != nil {
		return nil, err
	}
	key, err := NewKey()
	if err != nil {
		return nil, err
	}
	pub := key.Public().(ed25519.PublicKey)
	hostname, _ := os.Hostname() // best-effort display metadata; empty hostname is accepted

	var resp proto.PairStartResponse
	if err := postJSON(ctx, httpClientOrDefault(hc), APIURL(server, proto.PathPairStart), proto.PairStartRequest{
		PublicKey:     pub,
		Hostname:      hostname,
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		ClientVersion: clientVersion,
	}, &resp); err != nil {
		return nil, fmt.Errorf("start pairing: %w", err)
	}
	ttl := time.Duration(resp.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = defaultPairTTL
	}
	return &StartedPair{
		Server:      server,
		Key:         key,
		Fingerprint: string(domain.FingerprintOf(domain.PublicKey(pub))),
		Resp:        resp,
		TTL:         ttl,
	}, nil
}

// PollPair performs a single signed poll request for a started pairing.
func PollPair(ctx context.Context, hc *http.Client, started *StartedPair) (proto.PairPollResponse, error) {
	if started == nil || len(started.Key) != ed25519.PrivateKeySize || started.Resp.PairID == "" {
		return proto.PairPollResponse{}, errors.New("poll pairing: invalid pairing state")
	}
	req := proto.PairSignedRequest{
		PairID: started.Resp.PairID,
		Sig:    ed25519.Sign(started.Key, domain.PairSigningBytes(domain.PairingID(started.Resp.PairID), domain.PairActionPoll)),
	}
	var poll proto.PairPollResponse
	if err := postJSON(ctx, httpClientOrDefault(hc), APIURL(started.Server, proto.PathPairPoll), req, &poll); err != nil {
		return proto.PairPollResponse{}, err
	}
	return poll, nil
}

// WaitConfirmed polls until the web user confirms the pairing code. Transient
// failures (network, 5xx, 429) are retried until deadline; any other error
// means the pairing is gone and is returned immediately.
//
// report hears the first failure of a run of transient ones, and nil once
// polling works again.
func WaitConfirmed(ctx context.Context, hc *http.Client, clk kernel.Clock, started *StartedPair, pollInterval time.Duration, deadline time.Time, report func(error)) (proto.PairPollResponse, error) {
	return WaitConfirmedWithWake(ctx, hc, clk, started, pollInterval, deadline, nil, report)
}

// WaitConfirmedWithWake behaves like WaitConfirmed and additionally polls
// immediately whenever wake receives a signal (wake may be nil).
func WaitConfirmedWithWake(ctx context.Context, hc *http.Client, clk kernel.Clock, started *StartedPair, pollInterval time.Duration, deadline time.Time, wake <-chan struct{}, report func(error)) (proto.PairPollResponse, error) {
	if started == nil || len(started.Key) != ed25519.PrivateKeySize || started.Resp.PairID == "" {
		return proto.PairPollResponse{}, errors.New("poll pairing: invalid pairing state")
	}
	hc = httpClientOrDefault(hc)
	if clk == nil {
		clk = wallclock.Clock{}
	}
	if pollInterval <= 0 {
		pollInterval = defaultPollEvery
	}
	if report == nil {
		report = func(error) {}
	}
	var lastErr error
	for {
		if clk.Now().After(deadline) {
			if lastErr != nil {
				return proto.PairPollResponse{}, fmt.Errorf("the one-time code expired before it was confirmed (last error: %w); run the command again for a new code", lastErr)
			}
			return proto.PairPollResponse{}, errors.New("the one-time code expired before it was confirmed; run the command again for a new code")
		}
		poll, err := PollPair(ctx, hc, started)
		switch {
		case err == nil && poll.Status == proto.PairConfirmed:
			return poll, nil
		case err == nil:
			if lastErr != nil {
				report(nil)
			}
			lastErr = nil
		case ctx.Err() != nil:
			return proto.PairPollResponse{}, ctx.Err()
		case !Transient(err):
			return proto.PairPollResponse{}, fmt.Errorf("poll pairing: %w", err)
		default:
			if lastErr == nil {
				report(fmt.Errorf("poll pairing: %w", err))
			}
			lastErr = err
		}
		t := clk.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			t.Stop()
			return proto.PairPollResponse{}, ctx.Err()
		case <-wake:
			t.Stop()
		case <-t.C():
		}
	}
}

// FinalizePair completes a confirmed pairing and returns the assigned machine ID.
func FinalizePair(ctx context.Context, hc *http.Client, started *StartedPair) (proto.PairFinalizeResponse, error) {
	if started == nil || len(started.Key) != ed25519.PrivateKeySize || started.Resp.PairID == "" {
		return proto.PairFinalizeResponse{}, errors.New("finalize pairing: invalid pairing state")
	}
	var fin proto.PairFinalizeResponse
	req := proto.PairSignedRequest{
		PairID: started.Resp.PairID,
		Sig:    ed25519.Sign(started.Key, domain.PairSigningBytes(domain.PairingID(started.Resp.PairID), domain.PairActionFinalize)),
	}
	if err := postJSON(ctx, httpClientOrDefault(hc), APIURL(started.Server, proto.PathPairFinalize), req, &fin); err != nil {
		return proto.PairFinalizeResponse{}, fmt.Errorf("finalize pairing: %w", err)
	}
	return fin, nil
}

func postJSON(ctx context.Context, hc *http.Client, url string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var msg string
		var e struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(raw, &e); err == nil {
			msg = strings.TrimSpace(e.Message)
			if msg == "" {
				msg = strings.TrimSpace(e.Error)
			}
		}
		return &HTTPStatusError{Status: resp.StatusCode, Msg: msg}
	}
	return json.Unmarshal(raw, out)
}
