package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
)

const defaultClientTimeout = 10 * time.Second

// ClientConfig holds outbound settings for sending zero-content wake signals
// to a self-hosted push wake relay.
type ClientConfig struct {
	EndpointURL string
	BearerToken kernel.Secret
	Timeout     time.Duration
}

// CheckClientConfig validates cfg without making network calls.
// EndpointURL must be an https:// URL, or a loopback http:// URL
// (127.0.0.1, localhost, [::1]) for local tests and tunnels.
func CheckClientConfig(cfg ClientConfig) error {
	_, err := validateClientConfig(cfg)
	return err
}

func validateClientConfig(cfg ClientConfig) (string, error) {
	if cfg.Timeout < 0 {
		return "", fmt.Errorf("%w: timeout must not be negative", ErrConfig)
	}
	return resolveEndpointURL(cfg.EndpointURL)
}

func resolveEndpointURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: endpoint url is required", ErrConfig)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid endpoint url: %w", ErrConfig, err)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: endpoint url must not contain userinfo", ErrConfig)
	}
	host := u.Hostname()
	if host == "" {
		return "", fmt.Errorf("%w: endpoint url host is required", ErrConfig)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !isLoopbackHost(host) {
			return "", fmt.Errorf("%w: non-loopback endpoint must use https", ErrConfig)
		}
	default:
		return "", fmt.Errorf("%w: endpoint url scheme must be https", ErrConfig)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = Path
	}
	return u.String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Client implements pushapp.Sender by forwarding content-free wake signals to
// a stateless push wake relay. It is safe for concurrent use.
type Client struct {
	endpoint    string
	bearerToken kernel.Secret
	http        *http.Client
}

var _ pushapp.Sender = (*Client)(nil)

// NewClient constructs a relay Client. When hc is nil, a dedicated HTTP client
// with the configured timeout (default 10s) is constructed.
func NewClient(cfg ClientConfig, hc *http.Client) (*Client, error) {
	endpoint, err := validateClientConfig(cfg)
	if err != nil {
		return nil, err
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultClientTimeout
	}
	if hc == nil {
		tr := &http.Transport{ForceAttemptHTTP2: true}
		hc = &http.Client{Transport: tr, Timeout: timeout}
	}
	var tok kernel.Secret
	if trimmed := strings.TrimSpace(cfg.BearerToken.Reveal()); trimmed != "" {
		tok = kernel.NewSecret(trimmed)
	}
	return &Client{
		endpoint:    endpoint,
		bearerToken: tok,
		http:        hc,
	}, nil
}

// SendAlert sends a content-free alert wake request, dropping msg.Title and
// msg.Body so conversation text never leaves the self-hosted server.
func (c *Client) SendAlert(ctx context.Context, msg domain.AlertMessage) error {
	return c.post(ctx, WakeRequest{
		Type:        TypeAlert,
		Platform:    string(msg.Platform),
		Environment: string(msg.Environment),
		Token:       string(msg.DeviceToken),
		BranchID:    string(msg.BranchID),
		RunID:       string(msg.RunID),
		Kind:        string(msg.Kind),
	})
}

// SendLiveActivity sends a content-free Live Activity wake request, dropping
// msg.Title and msg.StatusText so conversation text never leaves the server.
func (c *Client) SendLiveActivity(ctx context.Context, msg domain.LiveActivityMessage) error {
	return c.post(ctx, WakeRequest{
		Type:        TypeLiveActivity,
		Environment: string(msg.Environment),
		Token:       string(msg.ActivityToken),
		BranchID:    string(msg.BranchID),
		Phase:       string(msg.Phase),
		Event:       msg.Event,
		StartedAt:   msg.StartedAt,
		UpdatedAt:   msg.UpdatedAt,
	})
}

func (c *Client) post(ctx context.Context, wake WakeRequest) error {
	body, err := json.Marshal(wake)
	if err != nil {
		return fmt.Errorf("push relay: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("push relay: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := c.bearerToken.Reveal(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: push relay transport: %w", domain.ErrRetryable, err)
	}
	defer resp.Body.Close()

	// Drain small response bodies to keep persistent connections reusable.
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes)); err != nil && resp.StatusCode == http.StatusOK {
		return fmt.Errorf("%w: push relay read response: %w", domain.ErrRetryable, err)
	}

	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent:
		return nil
	case resp.StatusCode == http.StatusGone:
		return fmt.Errorf("%w: push relay status %d", domain.ErrTokenInvalid, resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%w: push relay status %d", domain.ErrRetryable, resp.StatusCode)
	default:
		return fmt.Errorf("push relay: status %d", resp.StatusCode)
	}
}
