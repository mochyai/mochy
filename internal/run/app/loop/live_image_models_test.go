package loop_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// fakeImageModelCatalog implements app.ImageModelCatalog for tests (paired with
// model/app.Catalog for single_impl).
type fakeImageModelCatalog struct {
	mu      sync.Mutex
	entries []modelapp.ModelEntry
	err     error
	calls   int
}

func (f *fakeImageModelCatalog) List(_ context.Context, _ kernel.OwnerID) ([]modelapp.ModelEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]modelapp.ModelEntry(nil), f.entries...), nil
}

func (f *fakeImageModelCatalog) set(entries []modelapp.ModelEntry, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = entries
	f.err = err
}

func (f *fakeImageModelCatalog) listCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func testImageCatalogEntries() []modelapp.ModelEntry {
	imgCaps := modeldomain.Capabilities{
		Modalities: modeldomain.Modalities{
			In:  []modeldomain.Modality{modeldomain.ModalityText},
			Out: []modeldomain.Modality{modeldomain.ModalityImage},
		},
	}
	textCaps := modeldomain.Capabilities{
		Modalities: modeldomain.Modalities{
			In:  []modeldomain.Modality{modeldomain.ModalityText},
			Out: []modeldomain.Modality{modeldomain.ModalityText},
		},
	}
	return []modelapp.ModelEntry{
		{ID: "m_text", Key: "plain-chat", Name: "Plain Chat", Available: true, Caps: textCaps},
		{ID: "m_off", Key: "img-offline", Name: "Offline Image", Available: false, Caps: imgCaps},
		{ID: "m_a", Key: "img-alpha", Name: "Image Alpha", Description: "Fast sketching", Available: true, Caps: imgCaps},
		{ID: "m_b", Key: "img-beta", Name: "Image Beta", Description: "Studio photo", Available: true, Caps: imgCaps},
	}
}

func TestLiveImageModelsContextInjectionAndGating(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("inactive generate_image never queries catalog", func(t *testing.T) {
			t.Parallel()
			imgCat := &fakeImageModelCatalog{entries: testImageCatalogEntries()}
			h := newHarness(t, turn{text: "hi", stop: "stop"})
			h.ports = func(p *app.Ports) { p.ImageModels = imgCat }
			h.tool("lookup", idem, reply("ok"))
			h.mustDrive(app.Ended)

			if got := imgCat.listCalls(); got != 0 {
				t.Fatalf("ImageModels.List called %d times without generate_image, want 0", got)
			}
			r1 := strings.Join(render(h.model.input(0)), "\n")
			if strings.Contains(r1, "Available image models") {
				t.Fatalf("unexpected image model catalog without generate_image:\n%s", r1)
			}
		})

		t.Run("active generate_image injects only available image models and preserves folded state on transient error", func(t *testing.T) {
			t.Parallel()
			imgCat := &fakeImageModelCatalog{entries: testImageCatalogEntries()}
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{calls: []schema.ToolCall{call("c2", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"},
			)
			h.ports = func(p *app.Ports) { p.ImageModels = imgCat }
			h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
			h.tool(toolsdomain.ToolGenerateImage, idem, reply("ok"))
			round := 0
			h.tool("lookup", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				round++
				if round == 1 {
					// Transient failure before round 2 must not emit spurious removals.
					imgCat.set(nil, errors.New("catalog unavailable"))
				} else {
					// Before round 3, remove img-alpha and keep img-beta with updated description.
					next := testImageCatalogEntries()
					next[2].Available = false
					next[3].Description = "Studio photo v2"
					imgCat.set(next, nil)
				}
				return reply("ok")(ctx, inv)
			})
			h.mustDrive(app.Ended)

			r1 := strings.Join(render(h.model.input(0)), "\n")
			for _, want := range []string{"Available image models", "- img-alpha: Image Alpha: Fast sketching", "- img-beta: Image Beta: Studio photo"} {
				if !strings.Contains(r1, want) {
					t.Fatalf("round 1 missing %q:\n%s", want, r1)
				}
			}
			for _, forbid := range []string{"plain-chat", "img-offline"} {
				if strings.Contains(r1, forbid) {
					t.Fatalf("round 1 leaked %q:\n%s", forbid, r1)
				}
			}

			r2 := strings.Join(render(h.model.input(1)), "\n")
			if strings.Contains(r2, "Image models removed") {
				t.Fatalf("transient catalog error emitted spurious removal:\n%s", r2)
			}

			r3 := strings.Join(render(h.model.input(2)), "\n")
			if !strings.Contains(r3, "Image models updated") || !strings.Contains(r3, "Studio photo v2") || !strings.Contains(r3, "Image models removed (no longer available): img-alpha.") {
				t.Fatalf("round 3 missing expected image model delta:\n%s", r3)
			}
		})
	})
}
