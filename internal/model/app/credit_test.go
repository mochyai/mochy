package app

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

func TestMeteredChannelsPreserveOrderAndZeroGrant(t *testing.T) {
	system, err := NewSystemChannels([]SystemChannel{
		{ID: "second", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(0.0)},
		{ID: "free", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid"},
		{ID: "first", Format: domain.FormatOpenAI, BaseURL: "https://example.invalid", Grant: new(2.0)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var channels MeteredChannels = system.Metered
	var ids []string
	for id := range channels {
		ids = append(ids, id)
	}
	if !slices.Equal(ids, []string{"managed:second", "managed:first"}) {
		t.Fatal(ids)
	}
	if v, ok := channels.Grant("managed:second"); !ok || v != 0 {
		t.Fatal(v, ok)
	}
	if v, ok := channels.Grant("managed:first"); !ok || v != 2000000 {
		t.Fatal(v, ok)
	}
	if _, ok := channels.Grant("managed:free"); ok {
		t.Fatal("unmetered channel has a grant")
	}
	var empty MeteredChannels
	if _, ok := empty.Grant("managed:first"); ok {
		t.Fatal("nil channels has a grant")
	}
}
