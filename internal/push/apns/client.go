// Package apns implements an HTTP/2 APNs client with cached ES256 provider JWTs
// using only the Go standard library.
package apns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
)

const (
	DefaultProductionEndpoint = "https://api.push.apple.com"
	DefaultSandboxEndpoint    = "https://api.sandbox.push.apple.com"

	jwtRefreshInterval = 45 * time.Minute
	defaultHTTPTimeout = 15 * time.Second
	maxErrorBodyBytes  = 4096
)

// ErrConfig reports a missing or invalid APNs configuration field.
var ErrConfig = errors.New("apns: invalid config")

// Config holds the APNs provider signing key and endpoints.
type Config struct {
	KeyID              string
	TeamID             string
	BundleID           string
	PrivateKeyPEM      kernel.Secret
	ProductionEndpoint string
	SandboxEndpoint    string
}

// Check validates cfg without making network calls.
func Check(cfg Config) error {
	if strings.TrimSpace(cfg.KeyID) == "" {
		return fmt.Errorf("%w: key id is required", ErrConfig)
	}
	if strings.TrimSpace(cfg.TeamID) == "" {
		return fmt.Errorf("%w: team id is required", ErrConfig)
	}
	if strings.TrimSpace(cfg.BundleID) == "" {
		return fmt.Errorf("%w: bundle id is required", ErrConfig)
	}
	if _, err := parsePrivateKey([]byte(cfg.PrivateKeyPEM.Reveal())); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return nil
}

func parsePrivateKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	if len(bytes.TrimSpace(pemBytes)) == 0 {
		return nil, errors.New("private key is empty")
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("private key is not valid PEM")
	}
	var key any
	var err error
	if k, e := x509.ParsePKCS8PrivateKey(block.Bytes); e == nil {
		key = k
	} else if k, e2 := x509.ParseECPrivateKey(block.Bytes); e2 == nil {
		key = k
	} else {
		err = e
	}
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	ecKey, ok := key.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, errors.New("private key must be an ECDSA P-256 key")
	}
	return ecKey, nil
}

// Client delivers alert and live-activity notifications over HTTP/2 to APNs.
// It is safe for concurrent use.
type Client struct {
	keyID        string
	teamID       string
	bundleID     string
	key          *ecdsa.PrivateKey
	prodEndpoint string
	sandEndpoint string
	clock        kernel.Clock
	http         *http.Client

	mu        sync.Mutex
	cachedJWT string
	issuedAt  time.Time
}

var _ app.Sender = (*Client)(nil)

// New builds an APNs Client. When hc is nil, a dedicated HTTP/2-capable client
// is constructed without touching http.DefaultTransport.
func New(cfg Config, clock kernel.Clock, hc *http.Client) (*Client, error) {
	if err := Check(cfg); err != nil {
		return nil, err
	}
	if clock == nil {
		return nil, fmt.Errorf("%w: clock is required", ErrConfig)
	}
	key, err := parsePrivateKey([]byte(cfg.PrivateKeyPEM.Reveal()))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	prod := strings.TrimRight(strings.TrimSpace(cfg.ProductionEndpoint), "/")
	if prod == "" {
		prod = DefaultProductionEndpoint
	}
	sand := strings.TrimRight(strings.TrimSpace(cfg.SandboxEndpoint), "/")
	if sand == "" {
		sand = DefaultSandboxEndpoint
	}
	if hc == nil {
		tr := &http.Transport{ForceAttemptHTTP2: true}
		hc = &http.Client{Transport: tr, Timeout: defaultHTTPTimeout}
	}
	return &Client{
		keyID:        strings.TrimSpace(cfg.KeyID),
		teamID:       strings.TrimSpace(cfg.TeamID),
		bundleID:     strings.TrimSpace(cfg.BundleID),
		key:          key,
		prodEndpoint: prod,
		sandEndpoint: sand,
		clock:        clock,
		http:         hc,
	}, nil
}

// SendAlert sends an APNs user-visible alert notification. Non-iOS device
// registrations are ignored so mixed-platform accounts do not send Android
// tokens to APNs.
func (c *Client) SendAlert(ctx context.Context, msg domain.AlertMessage) error {
	if msg.Platform != "" && msg.Platform != domain.PlatformIOS {
		return nil
	}
	payload := map[string]any{
		"aps": map[string]any{
			"alert": map[string]string{
				"title": msg.Title,
				"body":  msg.Body,
			},
			"sound": "default",
		},
		"mochy": map[string]string{
			"branch_id": string(msg.BranchID),
			"run_id":    string(msg.RunID),
			"kind":      string(msg.Kind),
		},
	}
	return c.send(ctx, msg.Environment, msg.DeviceToken, c.bundleID, "alert", payload)
}

type liveActivityContentState struct {
	BranchID           string `json:"branchId"`
	Title              string `json:"title"`
	Phase              string `json:"phase"`
	StatusText         string `json:"statusText"`
	StartedAt          int64  `json:"startedAt"`
	UpdatedAt          int64  `json:"updatedAt"`
	HasPendingQuestion bool   `json:"hasPendingQuestion"`
}

// SendLiveActivity sends an APNs live-activity update or end push matching
// MochyCore.MochyRunActivityState.
func (c *Client) SendLiveActivity(ctx context.Context, msg domain.LiveActivityMessage) error {
	payload := map[string]any{
		"aps": map[string]any{
			"timestamp": msg.Timestamp,
			"event":     msg.Event,
			"content-state": liveActivityContentState{
				BranchID:           string(msg.BranchID),
				Title:              msg.Title,
				Phase:              string(msg.Phase),
				StatusText:         msg.StatusText,
				StartedAt:          msg.StartedAt,
				UpdatedAt:          msg.UpdatedAt,
				HasPendingQuestion: msg.HasPendingQuestion,
			},
		},
	}
	return c.send(ctx, msg.Environment, msg.ActivityToken, c.bundleID+".push-type.liveactivity", "liveactivity", payload)
}

func (c *Client) send(ctx context.Context, env domain.Environment, token domain.DeviceToken, topic, pushType string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("apns: encode payload: %w", err)
	}
	jwtTok, err := c.providerJWT()
	if err != nil {
		return err
	}
	endpoint := c.prodEndpoint
	if env == domain.EnvSandbox {
		endpoint = c.sandEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/3/device/"+string(token), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("apns: build request: %w", err)
	}
	req.Header.Set("Authorization", "bearer "+jwtTok)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", pushType)
	req.Header.Set("apns-priority", "10")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: apns transport: %w", domain.ErrRetryable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	var apnsErr struct {
		Reason string `json:"reason"`
	}
	if readErr == nil && len(raw) > 0 {
		if uerr := json.Unmarshal(raw, &apnsErr); uerr != nil {
			apnsErr.Reason = ""
		}
	}
	if apnsErr.Reason == "ExpiredProviderToken" {
		c.invalidateJWT()
	}
	switch {
	case resp.StatusCode == http.StatusGone,
		apnsErr.Reason == "BadDeviceToken",
		apnsErr.Reason == "Unregistered",
		apnsErr.Reason == "DeviceTokenNotForTopic":
		return fmt.Errorf("%w: apns status %d (%s)", domain.ErrTokenInvalid, resp.StatusCode, apnsErr.Reason)
	case resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode >= http.StatusInternalServerError ||
		apnsErr.Reason == "ExpiredProviderToken":
		return fmt.Errorf("%w: apns status %d (%s)", domain.ErrRetryable, resp.StatusCode, apnsErr.Reason)
	default:
		return fmt.Errorf("apns: status %d (%s)", resp.StatusCode, apnsErr.Reason)
	}
}

func (c *Client) invalidateJWT() {
	c.mu.Lock()
	c.cachedJWT = ""
	c.issuedAt = time.Time{}
	c.mu.Unlock()
}

func (c *Client) providerJWT() (string, error) {
	now := c.clock.Now().UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cachedJWT != "" && !now.Before(c.issuedAt) && now.Sub(c.issuedAt) < jwtRefreshInterval {
		return c.cachedJWT, nil
	}
	tok, err := signES256JWT(c.key, c.keyID, c.teamID, now.Unix())
	if err != nil {
		return "", err
	}
	c.cachedJWT = tok
	c.issuedAt = now
	return tok, nil
}

func signES256JWT(key *ecdsa.PrivateKey, keyID, teamID string, iat int64) (string, error) {
	hdrJSON, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{Alg: "ES256", Kid: keyID})
	if err != nil {
		return "", fmt.Errorf("apns: encode jwt header: %w", err)
	}
	clmJSON, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{Iss: teamID, Iat: iat})
	if err != nil {
		return "", fmt.Errorf("apns: encode jwt claims: %w", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(clmJSON)
	sum := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", fmt.Errorf("apns: sign jwt: %w", err)
	}
	var sig [64]byte
	r.FillBytes(sig[0:32])
	s.FillBytes(sig[32:64])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:]), nil
}
