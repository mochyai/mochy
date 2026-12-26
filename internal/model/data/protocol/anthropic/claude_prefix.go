package anthropic

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"

	"github.com/mochyai/mochy/internal/model/domain"
)

// claudePrefixKey is the runtime-only Extra holding the canonical digest of the
// request prefix (system, tools, relevant channel params, and prior
// non-thinking messages) under which an assistant reply's thinking blocks were
// signed. On replay, a mismatch treats the reply as lost so thinkingFrom drops
// the oldest segment cleanly without creating a mid-history thinking gap.
const claudePrefixKey = "claude_prefix"

// claudePrefixHasher maintains a linear rolling SHA-256 over the fields
// Anthropic binds thinking signatures to: top-level system text, the
// name-sorted tool set, any channel params overriding system/tools/messages,
// and each preceding message's non-thinking content blocks (all without
// cache_control).
type claudePrefixHasher struct {
	h hash.Hash
}

func newClaudePrefixHasher(system []anthropic.TextBlockParam, tools []anthropic.ToolUnionParam, params domain.DialectParams) *claudePrefixHasher {
	h := &claudePrefixHasher{h: sha256.New()}
	h.writeString("claude-prefix-v1")
	h.writeInt(len(system))
	for _, s := range system {
		h.writeString(s.Text)
	}
	h.writeTools(tools)
	h.writeBindingParams(params)
	return h
}

func (h *claudePrefixHasher) writeTools(tools []anthropic.ToolUnionParam) {
	type toolEntry struct {
		name string
		raw  []byte
	}
	entries := make([]toolEntry, 0, len(tools))
	for _, t := range tools {
		name := ""
		if n := t.GetName(); n != nil {
			name = *n
		}
		entries = append(entries, toolEntry{name: name, raw: canonicalJSON(t)})
	}
	slices.SortFunc(entries, func(a, b toolEntry) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(string(a.raw), string(b.raw)))
	})
	h.writeInt(len(entries))
	for _, e := range entries {
		h.writeString(e.name)
		h.writeBytes(e.raw)
	}
}

func (h *claudePrefixHasher) writeBindingParams(params domain.DialectParams) {
	if len(params) == 0 {
		h.writeInt(0)
		return
	}
	var keys []string
	for k := range params {
		if isClaudeBindingParam(k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	h.writeInt(len(keys))
	for _, k := range keys {
		h.writeString(k)
		h.writeBytes(canonicalJSON(params[k]))
	}
}

func isClaudeBindingParam(k string) bool {
	return k == "system" || strings.HasPrefix(k, "system.") ||
		k == "tools" || strings.HasPrefix(k, "tools.") ||
		k == "messages" || strings.HasPrefix(k, "messages.")
}

func (h *claudePrefixHasher) writeMessage(mp anthropic.MessageParam) {
	var blocks []anthropic.ContentBlockParamUnion
	for _, b := range mp.Content {
		if b.OfThinking != nil || b.OfRedactedThinking != nil {
			continue
		}
		blocks = append(blocks, b)
	}
	if len(blocks) == 0 {
		return
	}
	h.writeString(string(mp.Role))
	h.writeInt(len(blocks))
	for _, b := range blocks {
		h.writeBlock(b)
	}
}

func (h *claudePrefixHasher) writeBlock(b anthropic.ContentBlockParamUnion) {
	switch {
	case b.OfText != nil:
		h.writeString("text")
		h.writeString(b.OfText.Text)
	case b.OfImage != nil:
		h.writeString("image")
		h.writeImage(b.OfImage)
	case b.OfToolUse != nil:
		h.writeString("tool_use")
		h.writeString(b.OfToolUse.ID)
		h.writeString(b.OfToolUse.Name)
		h.writeBytes(canonicalJSON(b.OfToolUse.Input))
	case b.OfToolResult != nil:
		h.writeString("tool_result")
		h.writeString(b.OfToolResult.ToolUseID)
		if b.OfToolResult.IsError.Valid() && b.OfToolResult.IsError.Value {
			h.writeString("1")
		} else {
			h.writeString("0")
		}
		h.writeInt(len(b.OfToolResult.Content))
		for _, sub := range b.OfToolResult.Content {
			switch {
			case sub.OfText != nil:
				h.writeString("text")
				h.writeString(sub.OfText.Text)
			case sub.OfImage != nil:
				h.writeString("image")
				h.writeImage(sub.OfImage)
			default:
				h.writeString("other")
				h.writeBytes(canonicalJSON(sub))
			}
		}
	default:
		h.writeString("other")
		h.writeBytes(canonicalJSON(b))
	}
}

func (h *claudePrefixHasher) writeImage(img *anthropic.ImageBlockParam) {
	switch {
	case img.Source.OfURL != nil:
		h.writeString("url")
		h.writeString(img.Source.OfURL.URL)
	case img.Source.OfBase64 != nil:
		h.writeString("base64")
		h.writeString(string(img.Source.OfBase64.MediaType))
		h.writeString(img.Source.OfBase64.Data)
	default:
		h.writeString("other")
		h.writeBytes(canonicalJSON(img.Source))
	}
}

// sum returns the current 96-bit hex prefix digest without mutating h's state
// (hash.Hash.Sum guarantees the underlying hash is unchanged).
func (h *claudePrefixHasher) sum() string {
	return hex.EncodeToString(h.h.Sum(nil)[:12])
}

func (h *claudePrefixHasher) writeInt(n int) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(n))
	// sha256.Hash.Write never returns an error (stdlib hash.Hash contract).
	_, _ = h.h.Write(buf[:])
}

func (h *claudePrefixHasher) writeString(s string) {
	h.writeInt(len(s))
	// sha256.Hash.Write never returns an error (stdlib hash.Hash contract).
	_, _ = h.h.Write([]byte(s))
}

func (h *claudePrefixHasher) writeBytes(b []byte) {
	h.writeInt(len(b))
	// sha256.Hash.Write never returns an error (stdlib hash.Hash contract).
	_, _ = h.h.Write(b)
}

// canonicalJSON serializes v with deterministic map key ordering (Go's
// encoding/json sorts map keys). Raw JSON inputs (e.g. tool arguments) are
// re-encoded through a generic value when valid JSON so key order and
// whitespace differences do not cause false mismatches.
func canonicalJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var generic any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return raw
	}
	norm, err := json.Marshal(generic)
	if err != nil {
		return raw
	}
	return norm
}
