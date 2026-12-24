package app_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

func TestReadEntryRefusesAsNotFound(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.mustWrite(user, "skills/s/SKILL.md", "s", "")
		read := app.NewReadEntry(f.db, f.bind, f.blobs, f.cfg)
		tests := []struct {
			name string
			a    domain.Actor
			p    string
		}{
			{"other owner", other, "skills/s/SKILL.md"},
			{"other consumer prefix", mem, "skills/s/SKILL.md"},
			{"missing", user, "nope"},
		}
		for _, tt := range tests {
			if _, _, err := read.Do(f.ctx, tt.a, path(t, tt.p), 0, -1); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s: err = %v, want ErrNotFound", tt.name, err)
			}
			if _, _, err := app.NewEntryURL(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, tt.a, path(t, tt.p)); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s: url err = %v, want ErrNotFound", tt.name, err)
			}
		}
	})
}
