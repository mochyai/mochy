package relay

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/ratelimit"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
)

const defaultRatePerMinute = 120

// ServerConfig holds settings for hosting the stateless push wake relay HTTP
// handler alongside direct APNs credentials.
type ServerConfig struct {
	BearerToken   kernel.Secret
	RatePerMinute int
}

type serverHandler struct {
	sender      pushapp.Sender
	clk         kernel.Clock
	log         *slog.Logger
	bearerToken []byte
	limiter     *ratelimit.Limiter
}

// NewHandler builds a stateless HTTP handler for POST /api/push/relay. It does
// not touch any database and never logs device tokens.
func NewHandler(cfg ServerConfig, sender pushapp.Sender, clk kernel.Clock, log *slog.Logger) http.Handler {
	if sender == nil {
		panic("push/relay: nil sender")
	}
	if clk == nil {
		clk = wallclock.Clock{}
	}
	if log == nil {
		log = slog.Default()
	}
	rate := cfg.RatePerMinute
	if rate <= 0 {
		rate = defaultRatePerMinute
	}
	var bearer []byte
	if trimmed := strings.TrimSpace(cfg.BearerToken.Reveal()); trimmed != "" {
		bearer = []byte(trimmed)
	}
	return &serverHandler{
		sender:      sender,
		clk:         clk,
		log:         log,
		bearerToken: bearer,
		limiter:     ratelimit.New(clk, int64(rate), time.Minute),
	}
}

func (h *serverHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !h.limiter.Allow(clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
		return
	}
	if len(h.bearerToken) > 0 && !h.authorized(r.Header.Get("Authorization")) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var wake WakeRequest
	if err := decodeStrict(w, r.Body, maxBodyBytes, &wake); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid wake payload: "+err.Error())
		return
	}

	var sendErr error
	switch wake.Type {
	case TypeAlert:
		msg, err := synthesizeAlert(wake)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		sendErr = h.sender.SendAlert(r.Context(), msg)
	case TypeLiveActivity:
		msg, err := synthesizeLiveActivity(wake, h.clk.Now().Unix())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		sendErr = h.sender.SendLiveActivity(r.Context(), msg)
	default:
		writeError(w, http.StatusBadRequest, "push: unsupported wake type")
		return
	}

	switch {
	case sendErr == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(sendErr, domain.ErrTokenInvalid):
		writeError(w, http.StatusGone, "device token invalid")
	case errors.Is(sendErr, domain.ErrRetryable):
		h.log.WarnContext(r.Context(), "push relay: retryable upstream error", "type", wake.Type, "env", wake.Environment, "err", sendErr)
		writeError(w, http.StatusBadGateway, "upstream push error")
	default:
		h.log.WarnContext(r.Context(), "push relay: upstream error", "type", wake.Type, "env", wake.Environment, "err", sendErr)
		writeError(w, http.StatusBadGateway, "upstream push error")
	}
}

func (h *serverHandler) authorized(header string) bool {
	tok, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), h.bearerToken) == 1
}

func decodeStrict(w http.ResponseWriter, body io.ReadCloser, limit int64, dst any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, body, limit))
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if !errors.Is(dec.Decode(&extra), io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	httpkit.WriteJSON(w, status, map[string]string{"error": msg})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
