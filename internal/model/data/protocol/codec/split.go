package codec

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
)

// ValidJSONObject reports whether s is a single complete JSON object with no
// trailing non-whitespace tokens.
func ValidJSONObject(s string) bool {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// HasCorruptRune reports whether s contains a NUL byte or Unicode replacement rune.
func HasCorruptRune(s string) bool {
	return strings.ContainsRune(s, 0) || strings.ContainsRune(s, '\ufffd')
}

// SplitOnlyFrame wraps sp in an assistant frame carrying only app.StreamSplitKey.
func SplitOnlyFrame(sp *app.StreamSplit) *schema.Message {
	if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) == 0 {
		return nil
	}
	return &schema.Message{
		Role:  schema.Assistant,
		Extra: map[string]any{app.StreamSplitKey: sp},
	}
}
