// Package httpapi is the daemon's pairing entry: start, poll and finalize
// under /machine/v1/pair/. A daemon has no account yet, so these routes are
// unauthenticated; poll and finalize are signed with the pairing's key and
// starts are limited per address and in all. host mounts the handler under
// /api/ outside the identity middleware.
package httpapi

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
)

// Config wires the handler.
type Config struct {
	Service *app.Service
	// SiteURL is the web app's origin: pairings are approved on its devices
	// page. Empty sends the daemon no links, and its user types the code.
	SiteURL string
	Peers   httpkit.TrustedProxies
	Log     *slog.Logger
}

// DevicesPath is the web app's Settings → Devices route. Opened with
// ?pair=<token> it shows that pairing for approval.
const DevicesPath = "/chat/settings/devices"

// maxBody bounds a request body; the largest is a start with its labels.
const maxBody = 16 << 10

// Handler serves the pairing routes at their protocol paths.
func Handler(c Config) http.Handler {
	h := handler{c}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+proto.PathPairStart, h.start)
	mux.HandleFunc("POST "+proto.PathPairPoll, h.poll)
	mux.HandleFunc("POST "+proto.PathPairFinalize, h.finalize)
	return mux
}

type handler struct{ c Config }

func (h handler) start(w http.ResponseWriter, r *http.Request) {
	var req proto.PairStartRequest
	if !decode(w, r, &req) {
		return
	}
	meta := domain.Metadata{Hostname: req.Hostname, OS: req.OS, Arch: req.Arch, DaemonVersion: req.ClientVersion}
	sp, err := h.c.Service.StartPairing(r.Context(), req.PublicKey, meta, h.c.Peers.ClientIP(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	resp := proto.PairStartResponse{PairID: string(sp.ID), Code: sp.Code.Display(),
		ExpiresIn: int(domain.PairingTTL / time.Second)}
	if site := strings.TrimRight(h.c.SiteURL, "/"); site != "" {
		resp.DevicesURL = site + DevicesPath
		resp.VerifyURL = resp.DevicesURL + "?pair=" + string(sp.Token)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h handler) poll(w http.ResponseWriter, r *http.Request) {
	var req proto.PairSignedRequest
	if !decode(w, r, &req) {
		return
	}
	st, err := h.c.Service.PollPairing(r.Context(), domain.PairingID(req.PairID), req.Sig)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !st.Approved {
		writeJSON(w, http.StatusOK, proto.PairPollResponse{Status: proto.PairPending})
		return
	}
	writeJSON(w, http.StatusOK, proto.PairPollResponse{Status: proto.PairConfirmed, AccountLabel: st.Approver,
		MachineName: st.Name, ConfirmedVia: string(st.Via)})
}

func (h handler) finalize(w http.ResponseWriter, r *http.Request) {
	var req proto.PairSignedRequest
	if !decode(w, r, &req) {
		return
	}
	id, err := h.c.Service.FinalizePairing(r.Context(), domain.PairingID(req.PairID), req.Sig)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.c.Log.InfoContext(r.Context(), "machine: paired", "machine_id", id)
	writeJSON(w, http.StatusOK, proto.PairFinalizeResponse{MachineID: string(id)})
}

// fail answers err as the old routes did: {"error": message}.
func (h handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := Status(err)
	if status == http.StatusInternalServerError {
		h.c.Log.ErrorContext(r.Context(), "machine: pairing", "err", err)
	}
	writeJSON(w, status, map[string]string{"error": msg})
}

// Status maps a pairing error onto the status and the message the old
// routes answered with.
func Status(err error) (int, string) {
	switch {
	case errors.Is(err, app.ErrPairingNotFound):
		return http.StatusNotFound, "pairing code not found or expired"
	case errors.Is(err, app.ErrRateLimited):
		return http.StatusTooManyRequests, "too many pairing attempts, try again later"
	case errors.Is(err, app.ErrPairingsFull):
		return http.StatusTooManyRequests, "too many pending pairings, try again later"
	case errors.Is(err, app.ErrPairingSignature):
		return http.StatusUnauthorized, "invalid pairing signature"
	case errors.Is(err, domain.ErrPairingNotApproved):
		return http.StatusConflict, "pairing not confirmed yet"
	case errors.Is(err, domain.ErrMachineLimit):
		return http.StatusConflict, strings.TrimPrefix(err.Error(), "machine: ")
	case errors.Is(err, domain.ErrAlreadyPaired), errors.Is(err, domain.ErrKeyRevoked):
		return http.StatusConflict, "this key is already paired; pair again with a new one"
	case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrNotOwner):
		return http.StatusBadRequest, "invalid pairing request"
	}
	return http.StatusInternalServerError, "pairing failed"
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil {
		err = proto.DecodeStrict(data, v)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}
