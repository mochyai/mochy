package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestRedactedErrorNeverLeaksViaUnwrapOrAs(t *testing.T) {
	t.Parallel()
	const secret = "sk-TOP-SECRET-KEY-1234567890"
	sentinel := errors.New("sentinel")
	raw := fmt.Errorf("upstream failed with %s: %w", secret, sentinel)
	pe := &ProtocolError{Class: domain.FailUnavailable, Message: "bad " + secret}
	ee := &egress.Error{Kind: egress.KindUnreachable, Err: fmt.Errorf("dial %s", secret)}
	ue := &UsageError{Err: fmt.Errorf("stream %s", secret)}

	for name, err := range map[string]error{
		"plain":    raw,
		"protocol": pe,
		"egress":   ee,
		"usage":    ue,
	} {
		t.Run(name, func(t *testing.T) {
			red := redactWithKey(err, secret)
			if strings.Contains(red.Error(), secret) {
				t.Fatalf("Error() leaked secret: %s", red.Error())
			}
			if unwrapped := errors.Unwrap(red); unwrapped != nil {
				t.Fatalf("Unwrap() returned %v, want nil so raw secrets cannot leak", unwrapped)
			}
		})
	}

	redRaw := redactWithKey(raw, secret)
	if !errors.Is(redRaw, sentinel) {
		t.Fatal("Is(sentinel) = false, want true")
	}

	var gotPE *ProtocolError
	if !errors.As(redactWithKey(pe, secret), &gotPE) || gotPE.Class != domain.FailUnavailable || strings.Contains(gotPE.Message, secret) {
		t.Fatalf("As(*ProtocolError) = %+v, want redacted copy", gotPE)
	}
	var gotEE *egress.Error
	if !errors.As(redactWithKey(ee, secret), &gotEE) || gotEE.Kind != egress.KindUnreachable || strings.Contains(gotEE.Error(), secret) {
		t.Fatalf("As(*egress.Error) = %+v, want redacted copy", gotEE)
	}
	var gotUE *UsageError
	if !errors.As(redactWithKey(ue, secret), &gotUE) || strings.Contains(gotUE.Error(), secret) {
		t.Fatalf("As(*UsageError) = %+v, want redacted copy", gotUE)
	}
}
