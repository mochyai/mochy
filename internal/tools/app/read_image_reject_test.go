//go:build darwin || linux

package app_test

import (
	"image"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app"
)

// Old TestReadImageRejectsBadFiles; plan MP-22b: a side over 8000 px is
// refused before decoding, and a file with an image extension that holds
// something else says what it holds. Nothing is stored.
func TestReadImageRejectsBadFiles(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, data, want string }{
		{"login.png", "<!DOCTYPE html><html>Sign in</html>", "file has an image extension but its content is not a valid PNG/JPEG/GIF/WebP. Detected: HTML"},
		{"data.jpg", `{"error":"not found"}`, "file has an image extension but its content is not a valid PNG/JPEG/GIF/WebP. Detected: JSON"},
		{"doc.webp", "%PDF-1.7", "file has an image extension but its content is not a valid PNG/JPEG/GIF/WebP. Detected: PDF"},
		{"odd.gif", "\x01\x02\x03", "file has an image extension but its content is not a valid PNG/JPEG/GIF/WebP. Detected: bytes 010203"},
		{"empty.png", "", "image file is empty: "},
		{"bomb.png", encodePNG(t, image.NewGray(image.Rect(0, 0, 9000, 1))), "image is 9000x1; the largest Read accepts is 8000x8000"},
		{"cut.png", "\x89PNG\r\n\x1a\n", "cannot decode image: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, files := newImageSession(t)
			s.put(t, c.name, c.data)
			o := s.call(t, app.ToolReadFile, args("file_path", c.name))
			if got, want := text(o), `{"error":"`+c.want; !o.IsError || !strings.HasPrefix(got, want) {
				t.Fatalf("got %q (IsError %v), want prefix %q", got, o.IsError, want)
			}
			if len(files.stored) != 0 {
				t.Fatal("a refused image was stored")
			}
		})
	}
}

// Without the cloud space an image cannot be stored, so it is not shown:
// the read fails rather than stream bytes nothing holds.
func TestReadImageWithoutFiles(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "a.png", encodePNG(t, solid(8, 8)))
	o := s.call(t, app.ToolReadFile, args("file_path", "a.png"))
	if want := errText("images cannot be read here: File Space is unavailable"); !o.IsError || text(o) != want {
		t.Fatalf("got %q", text(o))
	}
}

// An image Read records a versioned FileState baseline: overwriting or deleting
// an unread image is refused before Read, external modifications after Read
// block Write, and a fresh image Read authorizes overwriting it.
func TestReadImageWitnessesWrite(t *testing.T) {
	t.Parallel()
	s, files := newImageSession(t)
	s.put(t, "a.png", encodePNG(t, solid(8, 8)))
	if o := s.call(t, app.ToolWriteFile, args("file_path", "a.png", "content", "x")); !o.IsError || !strings.Contains(text(o), notRead) {
		t.Fatalf("an unread image was overwritten: %s", text(o))
	}
	wantText(t, s.call(t, app.ToolDeleteFile, args("file_path", "a.png")), true, notRead)
	readImage(t, s, files, "a.png")
	s.put(t, "a.png", encodePNG(t, solid(4, 4)))
	if o := s.call(t, app.ToolWriteFile, args("file_path", "a.png", "content", "x")); !o.IsError || !strings.Contains(text(o), "modified since read") {
		t.Fatalf("stale write after external image change: %s", text(o))
	}
	readImage(t, s, files, "a.png")
	if o := s.call(t, app.ToolWriteFile, args("file_path", "a.png", "content", "x")); o.IsError {
		t.Fatalf("write after an image Read: %s", text(o))
	}
}
