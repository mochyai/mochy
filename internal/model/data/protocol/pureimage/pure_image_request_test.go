package pureimage

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestReferencePreflightUsesDecodedSize(t *testing.T) {
	t.Parallel()
	for n := 4; n <= 6; n++ {
		b64 := base64.StdEncoding.EncodeToString(make([]byte, n))
		for _, mode := range []pureImageMode{pureModeOpenAI, pureModeOpenRouter} {
			caps := &domain.ImageCapabilities{MaxInputImages: 1, MaxInputImageBytes: n}
			cfg := app.ModelConfig{Caps: domain.Capabilities{Image: caps}}
			refs := []pendingRef{{b64: b64}}
			if err := preflightPendingRefs(cfg, mode, 0, refs); err != nil {
				t.Fatalf("%d bytes at cap: %v", n, err)
			}
			caps.MaxInputImageBytes--
			err := preflightPendingRefs(cfg, mode, 0, refs)
			if pe, ok := errors.AsType[*app.ProtocolError](err); !ok || pe.Class != domain.FailBadRequest {
				t.Fatalf("%d bytes over cap: %v", n, err)
			}
		}
	}
}
