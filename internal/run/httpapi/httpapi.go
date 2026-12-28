// Package httpapi is the REST entry of run: posting a message to a branch,
// starting a tree or a fork, continue, regenerate, send-now, branch cancel,
// channel switching, leaf lookup, queued delivery updates, run queries,
// stop by admit key and deleting a branch with its runs.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// maxBody bounds a message admission body (room for up to 10 MiB of base64 images plus JSON).
const maxBody = 20 << 20

// smallBody bounds control request bodies that carry no user message content.
const smallBody = 16 << 10

// UseCases holds the concrete use cases registered by Register.
type UseCases struct {
	Admission         *app.Admission
	SendNow           *app.SendNow
	Queries           *app.Queries
	Stop              *app.StopByKey
	Delete            app.DeleteBranch
	Files             *filesapp.Keys
	DisableCloudSpace bool
	Router            *modelapp.Router
	Models            *modelapp.Catalog
	Tools             *toolsapp.Catalog
	SetDelivery       *inboxapp.SetDelivery
	Turns             *inboxapp.ListTurns
	Exec              *execapp.Service
	Conversation      *convapp.Service
	Configs           *app.Configs
	Branches          *actapp.BranchAccess
	Log               *slog.Logger
}

type handler struct {
	admission         *app.Admission
	sendNow           *app.SendNow
	queries           *app.Queries
	stop              *app.StopByKey
	del               app.DeleteBranch
	files             *filesapp.Keys
	disableCloudSpace bool
	router            *modelapp.Router
	models            *modelapp.Catalog
	tools             *toolsapp.Catalog
	setDelivery       *inboxapp.SetDelivery
	turns             *inboxapp.ListTurns
	exec              *execapp.Service
	conv              *convapp.Service
	configs           *app.Configs
	branches          *actapp.BranchAccess
	log               *slog.Logger
}

// Register adds the run routes over u to mux. Every request must carry the
// Principal identity's middleware put in its ctx.
func Register(mux *http.ServeMux, u UseCases) {
	log := u.Log
	if log == nil {
		log = slog.Default()
	}
	h := &handler{
		admission:         u.Admission,
		sendNow:           u.SendNow,
		queries:           u.Queries,
		stop:              u.Stop,
		del:               u.Delete,
		files:             u.Files,
		disableCloudSpace: u.DisableCloudSpace,
		router:            u.Router,
		models:            u.Models,
		tools:             u.Tools,
		setDelivery:       u.SetDelivery,
		turns:             u.Turns,
		exec:              u.Exec,
		conv:              u.Conversation,
		configs:           u.Configs,
		branches:          u.Branches,
		log:               log,
	}
	mux.HandleFunc("POST /branches/{id}/messages", h.send)
	mux.HandleFunc("POST /branches/{id}/send-now", h.sendNowRoute)
	mux.HandleFunc("POST /branches/{id}/continue", h.continueRun)
	mux.HandleFunc("POST /branches/{id}/regenerate", h.regenerate)
	mux.HandleFunc("POST /branches/{id}/compact", h.compactBranch)
	mux.HandleFunc("POST /trees", h.newTree)
	mux.HandleFunc("POST /trees/{id}/fork", h.fork)
	mux.HandleFunc("GET /runs/active", h.listActive)
	mux.HandleFunc("GET /runs/{id}", h.getRun)
	mux.HandleFunc("POST /runs/stop", h.stopByKey)
	mux.HandleFunc("DELETE /branches/{id}", h.deleteBranch)
	if h.exec != nil && h.queries != nil {
		mux.HandleFunc("POST /branches/{id}/cancel", h.cancelBranch)
	}
	if h.router != nil && h.queries != nil {
		mux.HandleFunc("POST /branches/{id}/switch-channel", h.switchChannel)
	}
	if h.conv != nil && h.queries != nil {
		mux.HandleFunc("GET /branches/{id}/leaf", h.branchLeaf)
	}
	if h.setDelivery != nil && h.sendNow != nil {
		mux.HandleFunc("PATCH /inbox/{item}/delivery", h.setInboxDelivery)
	}
	if h.configs != nil && h.configs.Selections != nil && h.conv != nil {
		mux.HandleFunc("GET /branches/{id}/agent-selection", h.getBranchSelection)
		mux.HandleFunc("PUT /branches/{id}/agent-selection", h.putBranchSelection)
	}
}

// errBadRequest marks a request that does not parse or validate.
var errBadRequest = errors.New("bad request")

var imageErrorCodes = []struct {
	err   error
	code  string
	strip bool
}{
	{err: domain.ErrImageTooMany, code: "binary_part_too_many"},
	{err: domain.ErrImageTooLarge, code: "binary_part_too_large"},
	{err: domain.ErrImageTotalTooLarge, code: "binary_total_too_large"},
	{err: domain.ErrImageMIMERequired, code: "binary_mime_required"},
	{err: domain.ErrImageMIME, code: "binary_mime_unsupported"},
	{err: domain.ErrImageEmpty, code: "binary_data_empty"},
	{err: domain.ErrImageDecode, code: "binary_decode_failed"},
	{err: domain.ErrImageCorrupt, code: "image_corrupt"},
	{err: domain.ErrImagePixelsTooLarge, code: "image_pixels_too_large"},
	{err: domain.ErrImageFormat, code: "invalid_content", strip: true},
	{err: domain.ErrImageKeyForbidden, code: "forbidden"},
	{err: domain.ErrModelImageUnsupported, code: "model_image_unsupported", strip: true},
	{err: domain.ErrModelAgentUnsupported, code: "model_agent_unsupported", strip: true},
	{err: domain.ErrInvalidImageParams, code: "invalid_image_params", strip: true},
	{err: modeldomain.ErrInvalidImageParams, code: "invalid_image_params", strip: true},
}

func imageErrorInfo(err error) (code, msg string, ok bool) {
	for _, c := range imageErrorCodes {
		if !errors.Is(err, c.err) {
			continue
		}
		text := err.Error()
		if i := strings.Index(text, c.err.Error()); i >= 0 {
			text = text[i:]
		}
		if c.strip {
			text = strings.TrimPrefix(text, c.err.Error()+": ")
		}
		return c.code, text, true
	}
	return "", "", false
}

// classifyError maps a use-case error to its HTTP status, machine-readable code
// and client-visible error message.
func classifyError(err error) (status int, code, msg string) {
	if c, m, ok := imageErrorInfo(err); ok {
		return http.StatusBadRequest, c, m
	}
	var sbDenied *envapp.ErrSandboxDenied
	switch {
	case errors.As(err, &sbDenied):
		return http.StatusForbidden, "forbidden", http.StatusText(http.StatusForbidden)
	case errors.Is(err, envapp.ErrSandboxLocked):
		return http.StatusForbidden, "sandbox_locked", err.Error()
	case errors.Is(err, envapp.ErrNoSandbox):
		return http.StatusServiceUnavailable, "sandbox_unavailable", err.Error()
	case errors.Is(err, envapp.ErrUnknownEnvironment):
		return http.StatusNotFound, "not_found", http.StatusText(http.StatusNotFound)
	case errors.Is(err, envapp.ErrInvalidInitialEnv):
		return http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, inboxdomain.ErrInboxFull):
		return http.StatusTooManyRequests, "inbox_full", err.Error()
	case errors.Is(err, inboxdomain.ErrItemTooLarge):
		return http.StatusBadRequest, "item_too_large", err.Error()
	case errors.Is(err, inboxdomain.ErrEmptyContent):
		return http.StatusBadRequest, "empty_content", err.Error()
	case errors.Is(err, inboxdomain.ErrInvalidDelivery):
		return http.StatusBadRequest, "invalid_delivery", err.Error()
	case errors.Is(err, inboxdomain.ErrNotPromotable):
		return http.StatusBadRequest, "invalid_inbox_item", err.Error()
	case errors.Is(err, toolsdomain.ErrUnknownToolGroup):
		return http.StatusBadRequest, "unknown_tool_group", err.Error()
	case errors.Is(err, agentdomain.ErrInvalidSpec):
		return http.StatusBadRequest, "invalid_spec", err.Error()
	case errors.Is(err, agentdomain.ErrModeConflict):
		return http.StatusBadRequest, "mode_conflict", err.Error()
	case errors.Is(err, agentdomain.ErrUnknownSkill):
		return http.StatusBadRequest, "unknown_skill", err.Error()
	case errors.Is(err, agentdomain.ErrModelRequired):
		return http.StatusBadRequest, "model_required", err.Error()
	case errors.Is(err, agentdomain.ErrPresetNotFound):
		return http.StatusNotFound, "preset_not_found", err.Error()
	case errors.Is(err, agentdomain.ErrDraftNotFound):
		return http.StatusNotFound, "draft_not_found", err.Error()
	case errors.Is(err, modelapp.ErrNotFound):
		return http.StatusNotFound, "model_not_found", err.Error()
	case errors.Is(err, app.ErrEnvPolicyMismatch):
		return http.StatusBadRequest, "env_policy_mismatch", err.Error()
	case errors.Is(err, envdomain.ErrIsolatedBoundaryRefused):
		return http.StatusForbidden, "isolated_boundary_refused", err.Error()
	case errors.Is(err, envdomain.ErrIsolationRequiresSandbox):
		return http.StatusBadRequest, "isolation_requires_sandbox", err.Error()
	case errors.Is(err, modeldomain.ErrUnknownChannel):
		return http.StatusBadRequest, "unknown_channel", modeldomain.ErrUnknownChannel.Error()
	case errors.Is(err, app.ErrUnsupportedContent):
		return http.StatusBadRequest, "unsupported_content", err.Error()
	case errors.Is(err, errBadRequest), errors.Is(err, kernel.ErrInvalidID),
		errors.Is(err, domain.ErrNoUserMessage), errors.Is(err, domain.ErrRegenerateNeedsBranch):
		return http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, domain.ErrForbidden), errors.Is(err, convdomain.ErrForbidden),
		errors.Is(err, envdomain.ErrForeignOwner), errors.Is(err, convdomain.ErrForkPointInvalid):
		return http.StatusForbidden, "forbidden", http.StatusText(http.StatusForbidden)
	case errors.Is(err, domain.ErrRunNotFound), errors.Is(err, execapp.ErrNotFound),
		errors.Is(err, inboxapp.ErrNotFound), errors.Is(err, convdomain.ErrBranchNotFound),
		errors.Is(err, convdomain.ErrBranchDeleted), errors.Is(err, convdomain.ErrTreeNotFound),
		errors.Is(err, convdomain.ErrTreeDeleted):
		return http.StatusNotFound, "not_found", http.StatusText(http.StatusNotFound)
	case errors.Is(err, domain.ErrSlotBusy):
		return http.StatusConflict, "RUN_ACTIVE", http.StatusText(http.StatusConflict)
	case errors.Is(err, domain.ErrNotContinuable):
		return http.StatusConflict, "not_continuable", http.StatusText(http.StatusConflict)
	case errors.Is(err, domain.ErrNothingToCompact):
		return http.StatusConflict, "nothing_to_compact", err.Error()
	case errors.Is(err, domain.ErrCompactionUnsupported):
		return http.StatusBadRequest, "compaction_unsupported", err.Error()
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return http.StatusConflict, "idempotency_conflict", http.StatusText(http.StatusConflict)
	case errors.Is(err, domain.ErrRunCancelled):
		return http.StatusConflict, "run_cancelled", http.StatusText(http.StatusConflict)
	case errors.Is(err, domain.ErrRunFinished):
		return http.StatusConflict, "run_finished", http.StatusText(http.StatusConflict)
	case errors.Is(err, app.ErrAdmitKeyTaken):
		return http.StatusConflict, "admit_key_taken", http.StatusText(http.StatusConflict)
	case errors.Is(err, domain.ErrReceiptDelivered):
		return http.StatusConflict, "receipt_delivered", http.StatusText(http.StatusConflict)
	case errors.Is(err, inboxdomain.ErrNotPending), errors.Is(err, inboxdomain.ErrItemClaimed),
		errors.Is(err, inboxdomain.ErrItemWithdrawn):
		return http.StatusConflict, "inbox_not_pending", http.StatusText(http.StatusConflict)
	case errors.Is(err, store.ErrVersionConflict), errors.Is(err, agentdomain.ErrConflict),
		errors.Is(err, filesdomain.ErrVersionConflict):
		return http.StatusConflict, "conflict", http.StatusText(http.StatusConflict)
	}
	return http.StatusInternalServerError, "internal_error", http.StatusText(http.StatusInternalServerError)
}

func (h *handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, msg := classifyError(err)
	if status == http.StatusInternalServerError {
		h.log.ErrorContext(r.Context(), "run/httpapi", "path", r.URL.Path, "err", err)
	}
	httpkit.WriteError(w, status, code, msg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}

// principal returns the caller; a request without one is refused, never
// served as anyone.
func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok || p.Owner == "" {
		httpkit.WriteError(w, http.StatusUnauthorized, "unauthenticated", http.StatusText(http.StatusUnauthorized))
		return kernel.Principal{}, false
	}
	return p, true
}

// decode reads one JSON object of at most maxBody bytes into v.
func decode(r *http.Request, v any) error { return decodeLimit(r, maxBody, v, false) }

// decodeLimit reads one JSON object of at most limit bytes into v; when
// allowEmpty is true, an empty body leaves v at its zero value.
func decodeLimit(r *http.Request, limit int64, v any, allowEmpty bool) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return fmt.Errorf("%w: body: %v", errBadRequest, err)
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("%w: body too large", errBadRequest)
	}
	if allowEmpty && len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) && (strings.Contains(ute.Field, "image_params") || strings.Contains(ute.Field, "ImageParams")) {
			return fmt.Errorf("%w: %v", domain.ErrInvalidImageParams, err)
		}
		return fmt.Errorf("%w: body: %v", errBadRequest, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: body: trailing data", errBadRequest)
	}
	return nil
}

func pathID[T kernel.IDType](r *http.Request) (T, error) {
	return kernel.ParseID[T](r.PathValue("id"))
}
