package toolrt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// ErrInvalidSnapshot reports a malformed ToolInfo or ToolSnapshot passed to
// SnapshotOf or ToolInfoOf.
var ErrInvalidSnapshot = errors.New("toolrt: invalid tool snapshot")

// canonicalToolPayload is the exact wire payload hashed to derive
// wire.ToolSnapshot.Hash. Field order and JSON tags are pinned.
type canonicalToolPayload struct {
	Name          string          `json:"name"`
	Desc          string          `json:"desc"`
	ParamsJSON    json.RawMessage `json:"params_json,omitempty"`
	CompatVersion int             `json:"compat_version"`
}

// SnapshotOf freezes info into a content-addressed wire.ToolSnapshot.
// compatVersion <= 0 is normalized to 1. ParamsJSON is encoded as canonical
// sorted-key JSON Schema so identical tool schemas always hash identically
// across processes, builds, and map iteration orders.
func SnapshotOf(info *llm.ToolInfo, compatVersion int) (wire.ToolSnapshot, error) {
	if info == nil || info.Name == "" {
		return wire.ToolSnapshot{}, fmt.Errorf("%w: missing tool name", ErrInvalidSnapshot)
	}
	if compatVersion <= 0 {
		compatVersion = 1
	}

	var paramsJSON json.RawMessage
	if info.ParamsOneOf != nil {
		js, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			return wire.ToolSnapshot{}, fmt.Errorf("%w: tool %q schema: %v", ErrInvalidSnapshot, info.Name, err)
		}
		if js != nil {
			raw, err := json.Marshal(js)
			if err != nil {
				return wire.ToolSnapshot{}, fmt.Errorf("%w: tool %q marshal schema: %v", ErrInvalidSnapshot, info.Name, err)
			}
			canon, err := canonicalizeJSON(raw)
			if err != nil {
				return wire.ToolSnapshot{}, fmt.Errorf("%w: tool %q canonicalize schema: %v", ErrInvalidSnapshot, info.Name, err)
			}
			paramsJSON = canon
		}
	}

	payload, err := encodeCanonical(canonicalToolPayload{
		Name:          info.Name,
		Desc:          info.Desc,
		ParamsJSON:    paramsJSON,
		CompatVersion: compatVersion,
	})
	if err != nil {
		return wire.ToolSnapshot{}, fmt.Errorf("%w: tool %q encode payload: %v", ErrInvalidSnapshot, info.Name, err)
	}
	sum := sha256.Sum256(payload)

	return wire.ToolSnapshot{
		Hash:          hex.EncodeToString(sum[:]),
		Name:          info.Name,
		Desc:          info.Desc,
		ParamsJSON:    paramsJSON,
		CompatVersion: compatVersion,
	}, nil
}

// ToolInfoOf reconstructs an *llm.ToolInfo from a frozen wire.ToolSnapshot
// without touching any live tool catalog. Because ParamsJSON stores sorted-key
// JSON, the resulting JSONSchema preserves sorted property order in its
// OrderedSchemas as well.
func ToolInfoOf(snap wire.ToolSnapshot) (*llm.ToolInfo, error) {
	if snap.Name == "" {
		return nil, fmt.Errorf("%w: missing tool name", ErrInvalidSnapshot)
	}
	out := &llm.ToolInfo{
		Name: snap.Name,
		Desc: snap.Desc,
	}
	trimmed := bytes.TrimSpace(snap.ParamsJSON)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out, nil
	}
	var js llm.JSONSchema
	if err := json.Unmarshal(trimmed, &js); err != nil {
		return nil, fmt.Errorf("%w: tool %q decode params: %v", ErrInvalidSnapshot, snap.Name, err)
	}
	out.ParamsOneOf = llm.NewParamsOneOfByJSONSchema(&js)
	return out, nil
}

// canonicalizeJSON decodes raw JSON (preserving exact numeric literals) and
// re-encodes it with lexicographically sorted object keys at every nesting
// level and without HTML escaping.
func canonicalizeJSON(raw []byte) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return encodeCanonical(v)
}

func encodeCanonical(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
