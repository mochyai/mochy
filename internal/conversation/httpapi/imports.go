package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/msg"
)

// maxImportBody bounds one batch conversation import request (20 MiB).
const maxImportBody int64 = 20 << 20

const (
	importCodeInvalid  = "invalid_conversation"
	importCodeInternal = "internal_error"
	importInternalText = "conversation import failed"
)

type importBatchRequest struct {
	Source        string               `json:"source"`
	Conversations []importConversation `json:"conversations"`
}

type importConversation struct {
	IdempotencyKey  string          `json:"idempotency_key"`
	TargetSessionID string          `json:"target_session_id,omitempty"`
	Title           string          `json:"title,omitempty"`
	Messages        []importMessage `json:"messages"`
}

type importMessage struct {
	Role                     msg.RoleType            `json:"role"`
	Content                  string                  `json:"content"`
	Name                     string                  `json:"name,omitempty"`
	ToolCalls                []msg.ToolCall          `json:"tool_calls,omitempty"`
	ToolCallID               string                  `json:"tool_call_id,omitempty"`
	ToolName                 string                  `json:"tool_name,omitempty"`
	ReasoningContent         string                  `json:"reasoning_content,omitempty"`
	UserInputMultiContent    []msg.MessageInputPart  `json:"user_input_multi_content,omitempty"`
	AssistantGenMultiContent []msg.MessageOutputPart `json:"assistant_gen_multi_content,omitempty"`
	Extra                    map[string]any          `json:"extra,omitempty"`
	Model                    string                  `json:"model,omitempty"`
	AgentID                  string                  `json:"agent_id,omitempty"`
	CreatedAt                *time.Time              `json:"created_at,omitempty"`
}

type importBatchResponse struct {
	Results []importResultJSON `json:"results"`
}

type importResultJSON struct {
	Index          int              `json:"index"`
	IdempotencyKey string           `json:"idempotency_key"`
	Status         string           `json:"status"`
	TreeID         string           `json:"tree_id,omitempty"`
	SessionID      string           `json:"session_id,omitempty"`
	MessageIDs     []int64          `json:"message_ids,omitempty"`
	Error          *importErrorJSON `json:"error,omitempty"`
}

type importErrorJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// importErrorCodes maps client-safe import failures to their response code and
// text; any other error is masked as internal_error and logged.
var importErrorCodes = []struct {
	err        error
	code, text string
}{
	{domain.ErrImportKeyConflict, "idempotency_conflict", "idempotency key was already used with different content"},
	{domain.ErrBranchNotFound, "session_not_found", "session not found"},
	{domain.ErrForbidden, "forbidden", "forbidden"},
	{app.ErrImportBusy, "session_busy", "session is being written; retry later"},
}

// importConversations serves POST /conversation-imports: imports a batch of
// conversations with per-minute rate limiting, per-item idempotency, strict
// validation, and base64 image ingestion.
func (h *handler) importConversations(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	req, err := decodeImportRequest(w, r)
	if err != nil {
		code := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		httpkit.WriteError(w, code, "invalid_import_request", err.Error())
		return
	}
	resp := importBatchResponse{Results: make([]importResultJSON, len(req.Conversations))}
	var valid []int
	for i, c := range req.Conversations {
		if err := checkImportConversation(c); err != nil {
			resp.Results[i] = failedImport(i, c.IdempotencyKey, importCodeInvalid, err.Error())
			continue
		}
		valid = append(valid, i)
	}
	if len(valid) > 0 {
		rs, err := h.imports.Do(r.Context(), p, req.Source, len(valid), func(ctx context.Context, i int) (app.ImportItem, error) {
			c := req.Conversations[valid[i]]
			ic, err := h.buildImportContent(ctx, p.Owner, c)
			return app.ImportItem{Key: c.IdempotencyKey, ImportContent: ic}, err
		})
		if errors.Is(err, app.ErrImportRateLimited) {
			httpkit.WriteError(w, http.StatusTooManyRequests, "rate_limited", "conversation import rate limit exceeded")
			return
		}
		if err != nil {
			h.log.ErrorContext(r.Context(), "conversation/httpapi: import failed", "source", req.Source, "err", err)
			httpkit.WriteError(w, http.StatusInternalServerError, importCodeInternal, importInternalText)
			return
		}
		for j, res := range rs {
			i := valid[j]
			resp.Results[i] = h.importResultOf(r.Context(), i, req.Conversations[i].IdempotencyKey, res, req.Source)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) importResultOf(ctx context.Context, i int, key string, rs app.ImportResult, source string) importResultJSON {
	if rs.Err == nil {
		st := "imported"
		if rs.Duplicate {
			st = "duplicate"
		}
		return importResultJSON{
			Index:          i,
			IdempotencyKey: key,
			Status:         st,
			TreeID:         string(rs.Tree),
			SessionID:      string(rs.Branch),
			MessageIDs:     rs.Nos,
		}
	}
	var inv importInvalidError
	if errors.As(rs.Err, &inv) || errors.Is(rs.Err, domain.ErrImportMalformed) {
		return failedImport(i, key, importCodeInvalid, rs.Err.Error())
	}
	for _, c := range importErrorCodes {
		if errors.Is(rs.Err, c.err) {
			return failedImport(i, key, c.code, c.text)
		}
	}
	h.log.ErrorContext(ctx, "conversation/httpapi: import item failed",
		"source", source, "idempotency_key", key, "index", i, "err", rs.Err)
	return failedImport(i, key, importCodeInternal, importInternalText)
}

func failedImport(i int, key, code, text string) importResultJSON {
	return importResultJSON{
		Index:          i,
		IdempotencyKey: key,
		Status:         "failed",
		Error:          &importErrorJSON{Code: code, Message: text},
	}
}

// decodeImportRequest reads one strict JSON object up to maxImportBody and
// validates batch envelope bounds.
func decodeImportRequest(w http.ResponseWriter, r *http.Request) (importBatchRequest, error) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxImportBody))
	dec.DisallowUnknownFields()
	var req importBatchRequest
	if err := dec.Decode(&req); err != nil {
		return req, fmt.Errorf("decode request: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return req, errors.New("request must contain one JSON object")
		}
		return req, fmt.Errorf("decode trailing data: %w", err)
	}
	if strings.TrimSpace(req.Source) == "" || utf8.RuneCountInString(req.Source) > 64 {
		return req, errors.New("source must contain 1 to 64 characters")
	}
	if len(req.Conversations) < 1 || len(req.Conversations) > 100 {
		return req, errors.New("conversations must contain 1 to 100 items")
	}
	total := 0
	for i, c := range req.Conversations {
		if n := utf8.RuneCountInString(c.IdempotencyKey); n < 1 || n > 128 {
			return req, fmt.Errorf("conversations[%d].idempotency_key must contain 1 to 128 characters", i)
		}
		if len(c.Messages) < 1 || len(c.Messages) > 2000 {
			return req, fmt.Errorf("conversations[%d].messages must contain 1 to 2000 items", i)
		}
		total += len(c.Messages)
	}
	if total > 10000 {
		return req, errors.New("batch must contain at most 10000 messages")
	}
	return req, nil
}

// checkImportConversation validates roles, tool-call/result pairing, and
// server-reserved extra keys for one conversation item.
func checkImportConversation(c importConversation) error {
	if c.TargetSessionID != "" && c.Title != "" {
		return errors.New("title is only allowed when target_session_id is omitted")
	}
	completed := map[string]bool{}
	var order []string
	for i, m := range c.Messages {
		switch m.Role {
		case "system", "user", "assistant", "tool":
		default:
			return fmt.Errorf("messages[%d].role is invalid", i)
		}
		if m.Role == "tool" {
			if m.ToolCallID == "" {
				return fmt.Errorf("messages[%d].tool_call_id is required for tool messages", i)
			}
			done, ok := completed[m.ToolCallID]
			if !ok {
				return fmt.Errorf("messages[%d].tool_call_id must reference an earlier tool call", i)
			}
			if done {
				return fmt.Errorf("messages[%d].tool_call_id already has a tool result", i)
			}
			completed[m.ToolCallID] = true
		} else if m.ToolCallID != "" || m.ToolName != "" {
			return fmt.Errorf("messages[%d] has tool result fields on a non-tool message", i)
		}
		if len(m.ToolCalls) > 0 && m.Role != "assistant" {
			return fmt.Errorf("messages[%d].tool_calls is only allowed for assistant messages", i)
		}
		for j, tc := range m.ToolCalls {
			if tc.ID == "" {
				return fmt.Errorf("messages[%d].tool_calls[%d].id is required", i, j)
			}
			if _, seen := completed[tc.ID]; seen {
				return fmt.Errorf("messages[%d].tool_calls[%d].id is duplicated", i, j)
			}
			completed[tc.ID] = false
			order = append(order, tc.ID)
		}
		for k := range m.Extra {
			if isReservedExtraKey(strings.ToLower(strings.TrimSpace(k))) {
				return fmt.Errorf("messages[%d].extra.%s is reserved by the server", i, k)
			}
		}
	}
	for _, id := range order {
		if !completed[id] {
			return fmt.Errorf("tool call %q has no tool result", id)
		}
	}
	return nil
}

// isReservedExtraKey reports extra keys only the server may write.
func isReservedExtraKey(k string) bool {
	switch k {
	case "hidden", "_display", "todo_reminder", "_reasoning_ms":
		return true
	}
	return strings.HasPrefix(k, "server_") || strings.HasPrefix(k, "_server")
}
