package control

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

func imageSelectFixture() []ModelEntry {
	imgCaps := domain.Capabilities{
		Modalities: domain.Modalities{
			In:  []domain.Modality{domain.ModalityText},
			Out: []domain.Modality{domain.ModalityImage},
		},
	}
	textCaps := domain.Capabilities{
		Modalities: domain.Modalities{
			In:  []domain.Modality{domain.ModalityText},
			Out: []domain.Modality{domain.ModalityText},
		},
	}
	return []ModelEntry{
		{ID: "mdl_text", Key: "plain-text", Name: "Plain Text", Available: true, Caps: textCaps},
		{ID: "mdl_unavail", Key: "img-offline", Name: "Image Offline", Available: false, Caps: imgCaps},
		{ID: "mdl_a", Key: "img-alpha", Name: "Image Alpha", Description: "Fast generator", Available: true, Caps: imgCaps},
		{ID: "mdl_b", Key: "img-beta", Name: "Image Beta", Description: "Detailed editor", Available: true, Caps: imgCaps},
	}
}

func TestResolveImageModelPrecedenceAndErrors(t *testing.T) {
	t.Parallel()
	entries := imageSelectFixture()

	t.Run("call overrides run, global and auto", func(t *testing.T) {
		res := ResolveImageModel(entries, "Image Beta", "img-alpha", "img-alpha")
		if res.Failure != ImageFailureNone || res.Entry == nil || res.Entry.Key != "img-beta" {
			t.Fatalf("got %+v, want img-beta", res)
		}
	})

	t.Run("call error does not fall back", func(t *testing.T) {
		for _, tc := range []struct {
			ref  string
			want ImageModelFailureKind
		}{
			{"missing-model", ImageFailureCallNotFound},
			{"plain-text", ImageFailureCallNotImage},
			{"img-offline", ImageFailureCallUnavailable},
		} {
			res := ResolveImageModel(entries, tc.ref, "img-alpha", "img-beta")
			if res.Entry != nil || res.Failure != tc.want {
				t.Fatalf("ref %q: got (%+v, %q), want failure %q", tc.ref, res.Entry, res.Failure, tc.want)
			}
			if len(res.Available) != 2 {
				t.Fatalf("ref %q: available len = %d, want 2", tc.ref, len(res.Available))
			}
		}
	})

	t.Run("run overrides global and auto", func(t *testing.T) {
		res := ResolveImageModel(entries, "", "img-beta", "img-alpha")
		if res.Failure != ImageFailureNone || res.Entry == nil || res.Entry.Key != "img-beta" {
			t.Fatalf("got %+v, want img-beta", res)
		}
	})

	t.Run("run error reports failure instead of falling back", func(t *testing.T) {
		for _, tc := range []struct {
			ref  string
			want ImageModelFailureKind
		}{
			{"missing-run", ImageFailureRunNotFound},
			{"plain-text", ImageFailureRunNotImage},
		} {
			res := ResolveImageModel(entries, "", tc.ref, "img-alpha")
			if res.Entry != nil || res.Failure != tc.want {
				t.Fatalf("ref %q: got (%+v, %q), want %q", tc.ref, res.Entry, res.Failure, tc.want)
			}
		}
	})

	t.Run("global default overrides auto", func(t *testing.T) {
		res := ResolveImageModel(entries, "", "", "img-beta")
		if res.Failure != ImageFailureNone || res.Entry == nil || res.Entry.Key != "img-beta" {
			t.Fatalf("got %+v, want img-beta", res)
		}
	})

	t.Run("stale or unavailable global default falls through to auto", func(t *testing.T) {
		for _, stale := range []string{"deleted-model", "plain-text", "img-offline"} {
			res := ResolveImageModel(entries, "", "", stale)
			if res.Failure != ImageFailureNone || res.Entry == nil || res.Entry.Key != "img-alpha" {
				t.Fatalf("global %q: got %+v, want img-alpha", stale, res)
			}
		}
	})

	t.Run("auto picks first available image model in catalog order", func(t *testing.T) {
		res := ResolveImageModel(entries, "", "", "")
		if res.Failure != ImageFailureNone || res.Entry == nil || res.Entry.Key != "img-alpha" {
			t.Fatalf("got %+v, want img-alpha", res)
		}
	})

	t.Run("none available fails", func(t *testing.T) {
		onlyOffline := entries[:2]
		res := ResolveImageModel(onlyOffline, "", "", "img-offline")
		if res.Entry != nil || res.Failure != ImageFailureNoneAvailable {
			t.Fatalf("got %+v, want none_available", res)
		}
	})
}

func TestValidateDefaultImageModel(t *testing.T) {
	t.Parallel()
	entries := imageSelectFixture()
	got, err := validateDefaultImageModel(entries, "  ")
	if err != nil || got != "" {
		t.Fatalf("empty: (%q, %v)", got, err)
	}
	got, err = validateDefaultImageModel(entries, "mdl_b")
	if err != nil || got != "img-beta" {
		t.Fatalf("by id: (%q, %v), want img-beta", got, err)
	}
	got, err = validateDefaultImageModel(entries, "Image Offline")
	if err != nil || got != "img-offline" {
		t.Fatalf("by name: (%q, %v), want img-offline", got, err)
	}
	if _, err := validateDefaultImageModel(entries, "plain-text"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-image: err = %v, want ErrInvalid", err)
	}
	if _, err := validateDefaultImageModel(entries, "missing"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing: err = %v, want ErrInvalid", err)
	}
}
