package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	usage "github.com/mochyai/mochy/internal/usage/domain"
)

var (
	errUnauthenticated        = errors.New("model: not authenticated")
	errBadRequest             = errors.New("model: bad request")
	errReservedKey            = errors.New("id is taken by an official channel")
	errClientExecutorDisabled = errors.New("client executor is disabled")
)

// statusOf maps an error to its status and a stable code. Earlier rows win.
var statusOf = []struct {
	err    error
	status int
	code   string
}{
	{usage.ErrCreditConflict, http.StatusConflict, "credit_conflict"},
	{usage.ErrBalanceOverflow, http.StatusUnprocessableEntity, "balance_overflow"},
	{usage.ErrInvalidCredit, http.StatusBadRequest, "invalid_credit"},
	{errUnauthenticated, http.StatusUnauthorized, "unauthenticated"},
	{identity.ErrNotAdmin, http.StatusForbidden, "forbidden"},
	{errBadRequest, http.StatusBadRequest, "bad_request"},
	{app.ErrNotFound, http.StatusNotFound, "not_found"},
	{domain.ErrBindingNotFound, http.StatusNotFound, "binding_not_found"},
	{domain.ErrNoBalance, http.StatusNotFound, "no_balance"},
	{errReservedKey, http.StatusConflict, "reserved_key"},
	{app.ErrConflict, http.StatusConflict, "version_conflict"},
	{domain.ErrChannelDeleted, http.StatusConflict, "channel_deleted"},
	{domain.ErrDeployAddress, http.StatusConflict, "deploy_address_fixed"},
	{domain.ErrDuplicateBinding, http.StatusConflict, "duplicate_binding"},
	{domain.ErrNoCandidate, http.StatusConflict, "no_candidate"},
	{domain.ErrNoReadyCandidate, http.StatusConflict, "no_ready_candidate"},
	{domain.ErrInvalidEndpoints, http.StatusUnprocessableEntity, "invalid_endpoints"},
	{errClientExecutorDisabled, http.StatusUnprocessableEntity, "client_executor_disabled"},
	{domain.ErrUnsupportedFormat, http.StatusBadRequest, "unsupported_format"},
	{domain.ErrInvalidFormat, http.StatusBadRequest, "invalid_format"},
	{domain.ErrInvalidBaseURL, http.StatusBadRequest, "invalid_base_url"},
	{domain.ErrMachineRequired, http.StatusBadRequest, "machine_required"},
	{domain.ErrInvalidLocation, http.StatusBadRequest, "invalid_location"},
	{domain.ErrSystemLocation, http.StatusBadRequest, "system_location"},
	{domain.ErrEnvKeyScope, http.StatusBadRequest, "env_key_scope"},
	{domain.ErrInvalidScope, http.StatusBadRequest, "invalid_scope"},
	{domain.ErrInvalidCredential, http.StatusBadRequest, "invalid_credential"},
	{domain.ErrScopeMismatch, http.StatusBadRequest, "scope_mismatch"},
	{domain.ErrBadOrder, http.StatusBadRequest, "bad_order"},
	{domain.ErrInvalidUpstream, http.StatusBadRequest, "invalid_upstream"},
	{domain.ErrInvalidCapabilities, http.StatusBadRequest, "invalid_capabilities"},
	{domain.ErrInvalidImageParams, http.StatusBadRequest, "invalid_image_params"},
	{domain.ErrInvalidWindow, http.StatusBadRequest, "invalid_context_window"},
	{domain.ErrInvalidCompactionThreshold, http.StatusBadRequest, "invalid_compaction_threshold"},
	{domain.ErrNameRequired, http.StatusBadRequest, "name_required"},
	{domain.ErrInvalidClientKey, http.StatusBadRequest, "invalid_id"},
	{domain.ErrInvalidFormats, http.StatusBadRequest, "invalid_formats"},
	{domain.ErrBindingFormatsNotSubset, http.StatusBadRequest, "invalid_binding_formats"},
	{domain.ErrInvalidRoutingPolicy, http.StatusBadRequest, "invalid_routing_policy"},
	{domain.ErrInvalidBalanceAdapter, http.StatusBadRequest, "invalid_balance_adapter"},
	{app.ErrInvalid, http.StatusBadRequest, "invalid"},
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type probeErrorBody struct {
	Code    string           `json:"code"`
	Message string           `json:"message"`
	Kind    domain.ProbeKind `json:"kind"`
	Status  int              `json:"status,omitempty"`
}

// writeError answers err. Mapped errors carry their message; an upstream
// answer is 502 with kind and status; anything else is 500 without detail.
func writeError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	for _, m := range statusOf {
		if errors.Is(err, m.err) {
			writeJSON(w, m.status, errorBody{Code: m.code, Message: err.Error()})
			return
		}
	}
	if up := (*domain.ProbeError)(nil); errors.As(err, &up) {
		writeJSON(w, http.StatusBadGateway, probeErrorBody{
			Code: "upstream_" + string(up.Kind), Message: up.Error(), Kind: up.Kind, Status: up.Status,
		})
		return
	}
	if log != nil && r != nil {
		log.ErrorContext(r.Context(), "model: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	writeJSON(w, http.StatusInternalServerError, errorBody{Code: "internal", Message: "internal error"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}

const (
	// maxBody bounds catalog and channel writes.
	maxBody = 16 << 20
	// maxProbeBody bounds a channel probe request.
	maxProbeBody = 64 << 10
	// maxSettingsBody bounds a model settings update.
	maxSettingsBody = 4 << 10
)

// decode reads a JSON body up to maxBody into v, rejecting unknown fields.
func decode(r *http.Request, v any) error {
	return decodeLimit(r, v, maxBody)
}

func decodeLimit(r *http.Request, v any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return nil
}
