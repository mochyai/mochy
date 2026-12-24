package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Capabilities reports a model's thinking ladder with its default, and
// its context window.
func TestCapabilitiesThinkingDefault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	uc := NewCatalog(newFakeCatalog(), newFakeChannels(), nil)
	levels := []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingHigh}
	m, err := uc.Create(ctx, domain.OwnerScope("o1"), "m", domain.Capabilities{
		Modalities: domain.Modalities{In: []domain.Modality{domain.ModalityText}},
		Thinking:   domain.ThinkingSupport{Levels: levels, Default: kernel.ThinkingHigh},
		Limits:     domain.Limits{ContextWindow: 1000, MaxOutput: 100},
	})
	if err != nil {
		t.Fatalf("create model: %v", err)
	}
	got, err := uc.Capabilities(ctx, "o1", m.ID)
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if got.ContextWindow != 1000 || !reflect.DeepEqual(got.Thinking.Levels, levels) || got.Thinking.Default != kernel.ThinkingHigh {
		t.Fatalf("Capabilities = %+v", got)
	}
}
