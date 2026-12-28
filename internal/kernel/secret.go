package kernel

import (
	"fmt"
	"log/slog"
)

const redacted = "[REDACTED]"

// Secret is the only plaintext credential type. The value leaves it only
// through Reveal: every fmt verb, encoding/json, encoding text and slog
// render "[REDACTED]". Where fmt cannot call methods (a Secret in an
// unexported field) it reflects into a pointer to a non-aggregate, which it
// prints as an address, never the plaintext.
type Secret struct{ p *secret }

type secret string

// NewSecret wraps v.
func NewSecret(v string) Secret {
	p := secret(v)
	return Secret{p: &p}
}

// Reveal returns the plaintext. The zero Secret reveals "".
func (s Secret) Reveal() string {
	if s.p == nil {
		return ""
	}
	return string(*s.p)
}

func (Secret) String() string   { return redacted }
func (Secret) GoString() string { return redacted }

// Format covers every verb, including %x and %q, which would otherwise
// bypass String.
func (Secret) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(redacted)) // fmt.Formatter has no error return
}

func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
