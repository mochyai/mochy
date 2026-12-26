// Package tool exposes the five database-backed memory tools (MemoryList,
// MemorySearch, MemoryRead, MemoryWrite, MemoryDelete) under tool.GroupMemory.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"

	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Tools returns the five database-backed memory tools backed by cards.
// Returns nil when cards is nil.
func Tools(cards *memoryapp.CardService) []toolrt.Tool {
	if cards == nil {
		return nil
	}
	return []toolrt.Tool{
		memoryListTool(cards),
		memorySearchTool(cards),
		memoryReadTool(cards),
		memoryWriteTool(cards),
		memoryDeleteTool(cards),
	}
}

type outcomeTool struct {
	info   *schema.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error)
}

var _ toolrt.OutcomeRunner = outcomeTool{}

func (t outcomeTool) Info(context.Context) (*schema.ToolInfo, error) { return t.info, nil }
func (t outcomeTool) Traits() tool.Traits                            { return t.traits }
func (t outcomeTool) Run(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	return t.run(ctx, sc, args)
}

func readTraits() tool.Traits {
	return tool.Traits{
		Idempotent:     tool.Yes,
		Yieldable:      tool.No,
		ConcurrentSafe: tool.Yes,
		Group:          tool.GroupMemory,
		Modes:          []string{"agent"},
		NoSpill:        true,
	}
}

func writeTraits() tool.Traits {
	return tool.Traits{
		Idempotent:     tool.No,
		Yieldable:      tool.No,
		ConcurrentSafe: tool.No,
		Group:          tool.GroupMemory,
		Modes:          []string{"agent"},
		NoSpill:        true,
	}
}

func toolInfo(name, desc string, params map[string]*schema.ParameterInfo) *schema.ToolInfo {
	return &schema.ToolInfo{
		Name:        name,
		Desc:        desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(params),
	}
}

// decodeStrictObject parses args as a single JSON object into dst while
// rejecting top-level null or non-objects, unknown or differently-cased keys,
// duplicate keys, explicit null field values, and trailing JSON tokens.
func decodeStrictObject(args string, allowedKeys map[string]bool, dst any) error {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		trimmed = "{}"
	}
	if err := validateJSONObject(trimmed, allowedKeys); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if !errors.Is(dec.Decode(&extra), io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}

func validateJSONObject(raw string, allowedKeys map[string]bool) error {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return errors.New("arguments must be a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := kTok.(string)
		if !ok {
			return errors.New("expected JSON object key")
		}
		if !allowedKeys[key] {
			return fmt.Errorf("unknown argument key %q", key)
		}
		if seen[key] {
			return fmt.Errorf("duplicate argument key %q", key)
		}
		seen[key] = true
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return err
		}
		if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			return fmt.Errorf("argument %q must not be null", key)
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return err
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return errors.New("unclosed JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}

var (
	listAllowedKeys   = map[string]bool{"section": true, "limit": true}
	searchAllowedKeys = map[string]bool{"query": true, "section": true, "limit": true}
	readAllowedKeys   = map[string]bool{"path": true}
	writeAllowedKeys  = map[string]bool{"path": true, "content": true, "old_string": true, "new_string": true, "expected_hash": true}
	deleteAllowedKeys = map[string]bool{"path": true, "expected_hash": true}
)

func jsonOutcome(v any) (toolrt.Outcome, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return toolrt.Outcome{}, err
	}
	return toolrt.Outcome{
		Result: &schema.ToolResult{
			Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: string(b)}},
		},
	}, nil
}

func settle(ctx context.Context, err error) (toolrt.Outcome, error) {
	if err == nil {
		return toolrt.Outcome{}, nil
	}
	if ctx.Err() != nil {
		return toolrt.Outcome{}, ctx.Err()
	}
	if isRecoverable(err) {
		return toolrt.ErrorOutcome(err), nil
	}
	return toolrt.Outcome{}, err
}

func isRecoverable(err error) bool {
	return errors.Is(err, memoryapp.ErrOff) ||
		errors.Is(err, domain.ErrCardNotFound) ||
		errors.Is(err, domain.ErrCardConflict) ||
		errors.Is(err, domain.ErrInvalidRelPath) ||
		errors.Is(err, domain.ErrInvalidCard) ||
		errors.Is(err, memoryapp.ErrEditMismatch)
}

func memoryListTool(cards *memoryapp.CardService) toolrt.Tool {
	return outcomeTool{
		info: toolInfo(
			memoryapp.ToolMemoryList,
			"List long-term memory cards in the database. Optionally filter by section (\"_global\" or a section name). Returns compact card metadata including content_hash.",
			map[string]*schema.ParameterInfo{
				"section": {Type: schema.String, Desc: "Optional section filter: \"_global\" for global cards or a section name."},
				"limit":   {Type: schema.Integer, Desc: "Optional maximum number of cards to return (default 100, max 200)."},
			},
		),
		traits: readTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				Section *string `json:"section"`
				Limit   *int    `json:"limit"`
			}
			if err := decodeStrictObject(args, listAllowedKeys, &a); err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			var section string
			if a.Section != nil {
				section = *a.Section
			}
			var limit int
			if a.Limit != nil {
				limit = *a.Limit
			}
			res, err := cards.List(ctx, sc.Owner, section, limit)
			if err != nil {
				return settle(ctx, err)
			}
			return jsonOutcome(res)
		},
	}
}

func memorySearchTool(cards *memoryapp.CardService) toolrt.Tool {
	return outcomeTool{
		info: toolInfo(
			memoryapp.ToolMemorySearch,
			"Search long-term memory cards by keywords or phrase across titles, summaries, and bodies. Returns ranked matches with rel_path and content_hash.",
			map[string]*schema.ParameterInfo{
				"query":   {Type: schema.String, Required: true, Desc: "Search query text."},
				"section": {Type: schema.String, Desc: "Optional section filter: \"_global\" or a section name."},
				"limit":   {Type: schema.Integer, Desc: "Optional maximum results to return (default 20, max 50)."},
			},
		),
		traits: readTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				Query   *string `json:"query"`
				Section *string `json:"section"`
				Limit   *int    `json:"limit"`
			}
			if err := decodeStrictObject(args, searchAllowedKeys, &a); err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			if a.Query == nil || strings.TrimSpace(*a.Query) == "" {
				return toolrt.ErrorOutcome(errors.New("query is required and must be non-empty")), nil
			}
			var section string
			if a.Section != nil {
				section = *a.Section
			}
			var limit int
			if a.Limit != nil {
				limit = *a.Limit
			}
			hits, err := cards.Search(ctx, sc.Owner, *a.Query, section, limit)
			if err != nil {
				return settle(ctx, err)
			}
			type hitJSON struct {
				RelPath     string    `json:"rel_path"`
				Section     string    `json:"section"`
				CardID      string    `json:"card_id"`
				Title       string    `json:"title"`
				Summary     string    `json:"summary"`
				ContentHash string    `json:"content_hash"`
				Pinned      bool      `json:"pinned,omitempty"`
				UpdatedAt   time.Time `json:"updated_at"`
			}
			out := make([]hitJSON, len(hits))
			for i, h := range hits {
				out[i] = hitJSON{
					RelPath:     h.RelPath,
					Section:     h.Section,
					CardID:      h.CardID,
					Title:       h.Title,
					Summary:     h.Summary,
					ContentHash: h.ContentHash,
					Pinned:      h.Pinned,
					UpdatedAt:   h.UpdatedAt,
				}
			}
			return jsonOutcome(map[string]any{"hits": out})
		},
	}
}

func memoryReadTool(cards *memoryapp.CardService) toolrt.Tool {
	return outcomeTool{
		info: toolInfo(
			memoryapp.ToolMemoryRead,
			"Read one long-term memory card by path (global/cards/<slug>.md or sections/<name>/cards/<slug>.md), returning full Markdown content and its current content_hash.",
			map[string]*schema.ParameterInfo{
				"path": {Type: schema.String, Required: true, Desc: "Card relative path: global/cards/<slug>.md or sections/<name>/cards/<slug>.md."},
			},
		),
		traits: readTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				Path *string `json:"path"`
			}
			if err := decodeStrictObject(args, readAllowedKeys, &a); err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			if a.Path == nil || *a.Path == "" {
				return toolrt.ErrorOutcome(errors.New("path is required")), nil
			}
			rec, err := cards.Read(ctx, sc.Owner, *a.Path, sc.Hidden)
			if err != nil {
				return settle(ctx, err)
			}
			return jsonOutcome(map[string]any{
				"rel_path":     rec.RelPath,
				"section":      rec.Section,
				"card_id":      rec.CardID,
				"title":        rec.Title,
				"summary":      rec.Summary,
				"content_hash": rec.ContentHash,
				"pinned":       rec.Pinned,
				"updated_at":   rec.UpdatedAt,
				"content":      rec.RawMarkdown,
			})
		},
	}
}

func memoryWriteTool(cards *memoryapp.CardService) toolrt.Tool {
	return outcomeTool{
		info: toolInfo(
			memoryapp.ToolMemoryWrite,
			"Create, replace, or edit a long-term memory card. Provide either full Markdown in content, OR old_string + new_string for an exact unique edit (mutually exclusive). Omit expected_hash ONLY when creating a new card; pass expected_hash from MemoryRead when replacing or editing an existing card.",
			map[string]*schema.ParameterInfo{
				"path":          {Type: schema.String, Required: true, Desc: "Card relative path: global/cards/<slug>.md or sections/<name>/cards/<slug>.md."},
				"content":       {Type: schema.String, Desc: "Full card Markdown including YAML frontmatter. Mutually exclusive with old_string/new_string."},
				"old_string":    {Type: schema.String, Desc: "Exact unique substring to replace in the existing card. Mutually exclusive with content; requires new_string and expected_hash."},
				"new_string":    {Type: schema.String, Desc: "Replacement string for old_string (required when old_string is provided; pass \"\" to delete matched text)."},
				"expected_hash": {Type: schema.String, Desc: "content_hash from MemoryRead. Omit only when creating a new card; required when replacing or editing."},
			},
		),
		traits: writeTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				Path         *string `json:"path"`
				Content      *string `json:"content"`
				OldString    *string `json:"old_string"`
				NewString    *string `json:"new_string"`
				ExpectedHash *string `json:"expected_hash"`
			}
			if err := decodeStrictObject(args, writeAllowedKeys, &a); err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			if a.Path == nil || *a.Path == "" {
				return toolrt.ErrorOutcome(errors.New("path is required")), nil
			}
			hasContent := a.Content != nil
			hasOld := a.OldString != nil
			hasNew := a.NewString != nil
			if hasContent && (hasOld || hasNew) {
				return toolrt.ErrorOutcome(errors.New("content is mutually exclusive with old_string/new_string")), nil
			}
			if hasOld != hasNew {
				return toolrt.ErrorOutcome(errors.New("old_string and new_string must both be provided together")), nil
			}
			if !hasContent && !hasOld {
				return toolrt.ErrorOutcome(errors.New("specify either content or old_string + new_string")), nil
			}
			req := memoryapp.WriteCardReq{
				Owner:   sc.Owner,
				RunID:   sc.Run,
				Hidden:  sc.Hidden,
				RelPath: *a.Path,
			}
			if a.Content != nil {
				req.Content = *a.Content
			}
			if a.OldString != nil {
				req.OldString = *a.OldString
				req.NewString = *a.NewString
			}
			if a.ExpectedHash != nil {
				req.ExpectedHash = *a.ExpectedHash
			}
			res, err := cards.Write(ctx, req)
			if err != nil {
				return settle(ctx, err)
			}
			resp := map[string]any{
				"rel_path":     res.Card.RelPath,
				"section":      res.Card.Section,
				"card_id":      res.Card.CardID,
				"content_hash": res.Card.ContentHash,
				"updated_at":   res.Card.UpdatedAt,
			}
			if res.Warning != "" {
				resp["warning"] = res.Warning
			}
			return jsonOutcome(resp)
		},
	}
}

func memoryDeleteTool(cards *memoryapp.CardService) toolrt.Tool {
	return outcomeTool{
		info: toolInfo(
			memoryapp.ToolMemoryDelete,
			"Delete a long-term memory card by path. Requires expected_hash from MemoryRead to prevent deleting a concurrently updated card.",
			map[string]*schema.ParameterInfo{
				"path":          {Type: schema.String, Required: true, Desc: "Card relative path: global/cards/<slug>.md or sections/<name>/cards/<slug>.md."},
				"expected_hash": {Type: schema.String, Required: true, Desc: "Current content_hash from MemoryRead."},
			},
		),
		traits: writeTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				Path         *string `json:"path"`
				ExpectedHash *string `json:"expected_hash"`
			}
			if err := decodeStrictObject(args, deleteAllowedKeys, &a); err != nil {
				return toolrt.ErrorOutcome(err), nil
			}
			if a.Path == nil || *a.Path == "" {
				return toolrt.ErrorOutcome(errors.New("path is required")), nil
			}
			if a.ExpectedHash == nil || *a.ExpectedHash == "" {
				return toolrt.ErrorOutcome(errors.New("expected_hash is required")), nil
			}
			if err := cards.Delete(ctx, memoryapp.DeleteCardReq{
				Owner:        sc.Owner,
				RunID:        sc.Run,
				Hidden:       sc.Hidden,
				RelPath:      *a.Path,
				ExpectedHash: *a.ExpectedHash,
			}); err != nil {
				return settle(ctx, err)
			}
			return jsonOutcome(map[string]any{
				"deleted":  true,
				"rel_path": *a.Path,
			})
		},
	}
}
