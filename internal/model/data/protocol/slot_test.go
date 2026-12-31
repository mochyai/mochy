package protocol_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestSlotBrowserDirectAccessHeader(t *testing.T) {
	t.Parallel()
	m := protocol.Models{}

	slot, h := m.Slot(domain.FormatAnthropic, egress.LocationBrowser)
	if slot.Header != "X-Api-Key" {
		t.Fatalf("anthropic browser slot = %+v, want X-Api-Key", slot)
	}
	if got := h.Get("Anthropic-Dangerous-Direct-Browser-Access"); got != "true" {
		t.Fatalf("direct browser header = %q, want true", got)
	}
	// Mutating returned header must not affect subsequent calls.
	h.Set("Anthropic-Dangerous-Direct-Browser-Access", "mutated")
	_, h2 := m.Slot(domain.FormatAnthropic, egress.LocationBrowser)
	if got := h2.Get("Anthropic-Dangerous-Direct-Browser-Access"); got != "true" {
		t.Fatalf("second call header = %q, want true", got)
	}

	for _, loc := range []egress.Location{egress.LocationServer, egress.LocationMachine} {
		_, h := m.Slot(domain.FormatAnthropic, loc)
		if h != nil {
			t.Errorf("anthropic at %s returned headers %v, want nil", loc, h)
		}
	}

	for _, f := range []domain.Format{
		domain.FormatOpenAI,
		domain.FormatOpenAIResponses,
		domain.FormatOpenRouter,
		domain.FormatGoogle,
	} {
		_, h := m.Slot(f, egress.LocationBrowser)
		if h != nil {
			t.Errorf("format %s at browser returned headers %v, want nil", f, h)
		}
	}

	zeroSlot, zeroHdr := m.Slot(domain.Format("unknown"), egress.LocationBrowser)
	if zeroSlot != (egress.AuthSlot{}) || zeroHdr != nil {
		t.Fatalf("unknown format = (%+v, %v), want zero", zeroSlot, zeroHdr)
	}
}
