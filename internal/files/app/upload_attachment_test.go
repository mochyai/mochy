package app_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\nfake")

func TestUploadChatImage(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		m, err := f.upload(user, app.UploadImage, "hello world.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		if m.Key != "u/u1/hello_world.png" {
			t.Fatalf("key %q, want u/u1/hello_world.png", m.Key)
		}
		if m.Name != "hello_world.png" || m.MediaType != "image/png" || m.Size != int64(len(pngBytes)) {
			t.Fatalf("meta %+v", m)
		}
		obj, _, _ := f.object(user.Owner, m.ID)
		if obj.State() != domain.Committed || !f.has(m.Key) {
			t.Fatalf("state %s, blob %v", obj.State(), f.has(m.Key))
		}
	})
}

func TestUploadRules(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		kind      app.UploadKind
		filename  string
		mediaType string
		data      []byte
		want      error
		wantName  string
		wantKey   string
	}{
		{"jpeg image", app.UploadImage, "a.jpg", "image/jpeg", pngBytes, nil, "a.jpg", "u/u1/a.jpg"},
		{"webp image", app.UploadImage, "a.webp", "image/webp", pngBytes, nil, "a.webp", "u/u1/a.webp"},
		{"gif image", app.UploadImage, "a.gif", "image/gif", pngBytes, nil, "a.gif", "u/u1/a.gif"},
		{"bmp refused as image", app.UploadImage, "a.bmp", "image/bmp", pngBytes, domain.ErrMediaUnsupported, "", ""},
		{"svg refused as image", app.UploadImage, "a.svg", "image/svg+xml", pngBytes, domain.ErrMediaUnsupported, "", ""},
		{"image needs a type", app.UploadImage, "a.png", "", []byte("plain text"), domain.ErrMediaUnsupported, "", ""},
		{"too large", app.UploadFile, "big.bin", "application/octet-stream", make([]byte, 65), domain.ErrTooLarge, "", ""},
		{"traversal name", app.UploadFile, "../../etc/passwd", "text/plain", []byte("x"), nil, "passwd", "u/u1/passwd"},
		{"empty name", app.UploadFile, "", "text/plain", []byte("x"), nil, "file", "u/u1/file"},
		{"detected type", app.UploadFile, "notes", "", []byte("plain text"), nil, "notes", "u/u1/notes"},
		{"file that is an image", app.UploadFile, "pic.png", "image/png", pngBytes, nil, "pic.png", "u/u1/pic.png"},
		{"empty file", app.UploadFile, "e.txt", "text/plain", nil, nil, "e.txt", "u/u1/e.txt"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runStore(t, func(t *testing.T, f *fx) {
				m, err := f.upload(user, tt.kind, tt.filename, tt.mediaType, tt.data)
				if !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				if tt.want != nil {
					return
				}
				if m.Name != tt.wantName || m.Key != tt.wantKey {
					t.Fatalf("meta %+v, want name %q key %q", m, tt.wantName, tt.wantKey)
				}
			})
		})
	}
}

// Platform row 11 at the use-case layer: keys are checked against the
// caller's prefix, trailing slash included, and every refusal reads alike;
// an own key the store has no record of is TestKeyAccessUnrecorded's.
func TestKeyAccess(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		mine, err := f.upload(user, app.UploadImage, "a.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		user10 := domain.Actor{Owner: "u10"}
		theirs, err := f.upload(user10, app.UploadFile, "b.txt", "text/plain", []byte("b"))
		if err != nil {
			t.Fatal(err)
		}
		access := app.NewKeyAccess(f.db, f.bind)
		if got, err := access.Do(f.ctx, user.Owner, mine.Key); err != nil || got != mine {
			t.Fatalf("own key = %+v, %v; want %+v", got, err, mine)
		}
		for _, key := range []string{
			theirs.Key,         // u/u10/... read by u1
			"other/secret.txt", // outside u/<owner>/
			"../../etc/passwd", // traversal
			"",
		} {
			_, err := access.Do(f.ctx, user.Owner, key)
			if !errors.Is(err, domain.ErrForbiddenKey) {
				t.Errorf("key %q: err = %v, want ErrForbiddenKey", key, err)
			} else if err.Error() != domain.ErrForbiddenKey.Error() {
				t.Errorf("key %q: text %q tells the reason", key, err)
			}
		}
	})
}

func TestKeyAccessPendingUpload(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		up, err := f.begin(user, domain.UseAttachment, declOf("late"), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.NewKeyAccess(f.db, f.bind).Do(f.ctx, user.Owner, f.key(user.Owner, up.ID)); !errors.Is(err, domain.ErrObjectNotReady) {
			t.Fatalf("pending object = %v, want ErrObjectNotReady", err)
		}
	})
}

func TestReadBytes(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		m, err := f.upload(user, app.UploadImage, "a.png", "image/png", pngBytes)
		if err != nil {
			t.Fatal(err)
		}
		data, got, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, m.Key, app.MaxInlineBytes)
		if err != nil || string(data) != string(pngBytes) || got != m {
			t.Fatalf("read = %q, %+v, %v", data, got, err)
		}
		if _, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, user.Owner, m.Key, 3); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("over the bound = %v, want ErrTooLarge", err)
		}
		if _, _, err := app.NewReadBytes(f.db, f.bind, f.blobs, f.cfg).Do(f.ctx, other.Owner, m.Key, app.MaxInlineBytes); !errors.Is(err, domain.ErrForbiddenKey) {
			t.Fatalf("other owner = %v, want ErrForbiddenKey", err)
		}
		if app.MaxInlineBytes != 10<<20 {
			t.Fatalf("MaxInlineBytes = %d, want 10 MiB", app.MaxInlineBytes)
		}
	})
}
