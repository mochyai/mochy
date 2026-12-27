package loop

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// TestCheckPrefixUsesProjectedPrefixState verifies that attempt.checkPrefix
// computes Layer-1 prefix state AFTER Stage-1 image projection/eviction via
// ProjectedPrefixState, catching prefix invalidation when the vision pool
// crosses VisionMaxImages (60 -> 61) and evicts earlier images.
func TestCheckPrefixUsesProjectedPrefixState(t *testing.T) {
	t.Parallel()
	var drifts []PrefixDrift
	a := &attempt{
		d: &Driver{
			registry: wire.NewRegistry(),
			log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			onPrefixDrift: func(pd PrefixDrift) {
				drifts = append(drifts, pd)
			},
		},
		spec: AttemptSpec{
			Run:    "r-current",
			Branch: "b1",
			Config: AttemptConfig{
				Caps: modeldomain.Capabilities{
					Modalities: modeldomain.Modalities{
						In:  []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
						Out: []modeldomain.Modality{modeldomain.ModalityText},
					},
				},
			},
		},
	}

	addImageTurn := func(idx int) {
		n := wire.Node{
			ID:     kernel.NodeID(fmt.Sprintf("u%02d", idx)),
			Role:   wire.RoleUser,
			Origin: wire.Origin{Run: kernel.RunID(fmt.Sprintf("r%02d", idx))},
			Parts: wire.Parts{
				wire.Text{Text: fmt.Sprintf("img %d", idx)},
				wire.Image{Key: fmt.Sprintf("k/%02d", idx), Mime: "image/png"},
			},
		}
		a.entries = append(a.entries, wire.PathEntry{Entry: n})
	}
	for i := range domain.VisionMaxImages {
		addImageTurn(i)
	}

	// Round 1: 60 images — no eviction yet.
	p60, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline()})
	if err != nil {
		t.Fatal(err)
	}
	_, _, proj60, err := a.materializeProjected(&p60, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a.checkPrefix(context.Background(), &p60, proj60)
	if len(drifts) != 0 {
		t.Fatalf("round 1 drifts = %+v, want none", drifts)
	}

	// Round 2: 61st image crosses VisionMaxImages and evicts older images.
	addImageTurn(domain.VisionMaxImages)
	p61, err := domain.CompileContext(domain.CompileInput{Entries: a.timeline()})
	if err != nil {
		t.Fatal(err)
	}
	_, _, proj61, err := a.materializeProjected(&p61, false, false)
	if err != nil {
		t.Fatal(err)
	}
	a.checkPrefix(context.Background(), &p61, proj61)

	if len(drifts) != 1 {
		t.Fatalf("round 2 drifts = %d (%+v), want 1 unexpected drift", len(drifts), drifts)
	}
	if chk := drifts[0].Check; !chk.Drifted || chk.Allowed || chk.Reason != domain.PrefixUnexpectedDrift {
		t.Fatalf("round 2 drift check = %+v, want unexpected drift", chk)
	}
}
