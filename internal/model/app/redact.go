package app

import (
	"errors"
	"strings"

	"github.com/mochyai/mochy/internal/egress"
)

// An upstream can echo the credential in its failure. Keep classification via
// Is/As without ever exposing the raw unredacted cause via Unwrap.
func (a *attempt) redact(err error) error {
	return redactWithKey(err, a.key.Reveal())
}

func redactWithKey(err error, key string) error {
	if err == nil || key == "" {
		return err
	}
	message := err.Error()
	if !strings.Contains(message, key) {
		return err
	}
	return &redactedError{
		cause:   err,
		key:     key,
		message: strings.ReplaceAll(message, key, "[REDACTED]"),
	}
}

type redactedError struct {
	cause   error
	key     string
	message string
}

func (e *redactedError) Error() string { return e.message }

func (e *redactedError) Is(target error) bool { return errors.Is(e.cause, target) }

// As matches only known internal typed errors and scrubs any embedded key
// before assigning to target so raw upstream errors never escape redaction.
func (e *redactedError) As(target any) bool {
	switch dst := target.(type) {
	case **ProtocolError:
		var pe *ProtocolError
		if !errors.As(e.cause, &pe) || pe == nil {
			return false
		}
		cp := *pe
		cp.Message = strings.ReplaceAll(cp.Message, e.key, "[REDACTED]")
		*dst = &cp
		return true
	case **OutputTooLong:
		var otl *OutputTooLong
		if !errors.As(e.cause, &otl) || otl == nil {
			return false
		}
		cp := *otl
		cp.Err = redactWithKey(cp.Err, e.key)
		*dst = &cp
		return true
	case **UsageError:
		var ue *UsageError
		if !errors.As(e.cause, &ue) || ue == nil {
			return false
		}
		cp := *ue
		cp.Err = redactWithKey(cp.Err, e.key)
		*dst = &cp
		return true
	case **egress.Error:
		var ee *egress.Error
		if !errors.As(e.cause, &ee) || ee == nil {
			return false
		}
		cp := *ee
		cp.Err = redactWithKey(cp.Err, e.key)
		*dst = &cp
		return true
	case **ImageUndeliverable:
		var ie *ImageUndeliverable
		if !errors.As(e.cause, &ie) || ie == nil {
			return false
		}
		cp := *ie
		*dst = &cp
		return true
	}
	return false
}
