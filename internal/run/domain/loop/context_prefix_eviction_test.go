package loop

import (
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// ProjectedPrefixState hashes the post-Stage-1 projected entries so CheckPrefixDrift
// accurately detects prefix invalidation when the vision pool evicts older images
// across the 60-image watermark, whereas pre-projection PrefixState misses it.
func TestProjectedPrefixStateCatchesImageEvictionDrift(t *testing.T) {
	t.Parallel()
	var entries []wire.PathEntry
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
		entries = append(entries, wire.PathEntry{Entry: n})
	}
	for i := range VisionMaxImages {
		addImageTurn(i)
	}
	p60, err := CompileContext(CompileInput{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	proj60 := ProjectContextImages(ImageProjectionInput{
		Mode:    ProjectVisionChat,
		Entries: entries,
		Body:    p60.ProjectionBody(),
	})
	if proj60.Err != nil {
		t.Fatal(proj60.Err)
	}
	st60 := p60.ProjectedPrefixState(entries, proj60.Entries)

	// Adding the 61st distinct image crosses VisionMaxImages (60) and evicts
	// earlier images down to VisionRetainImages (20), rewriting earlier entries.
	addImageTurn(VisionMaxImages)
	p61, err := CompileContext(CompileInput{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	proj61 := ProjectContextImages(ImageProjectionInput{
		Mode:    ProjectVisionChat,
		Entries: entries,
		Body:    p61.ProjectionBody(),
	})
	if proj61.Err != nil {
		t.Fatal(proj61.Err)
	}
	st61 := p61.ProjectedPrefixState(entries, proj61.Entries)

	// Pre-projection PrefixState falsely reports stable because raw entries did not change.
	if rawChk := CheckPrefixDrift(p60.PrefixState(), p61.PrefixState()); rawChk.Drifted {
		t.Fatalf("expected raw pre-projection PrefixState to be stable, got %+v", rawChk)
	}
	// Post-projection ProjectedPrefixState accurately catches the eviction drift.
	chk := CheckPrefixDrift(st60, st61)
	if !chk.Drifted || chk.Allowed || chk.Reason != PrefixUnexpectedDrift {
		t.Fatalf("ProjectedPrefixState CheckPrefixDrift = %+v, want unexpected drift", chk)
	}
}
