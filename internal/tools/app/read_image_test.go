//go:build darwin || linux

package app_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app"
)

// Old TestReadImagePassesFittingPNGAndJPEGThrough: an image within the
// limits is stored as it is, with a one-line summary.
func TestReadImagePassesFittingThrough(t *testing.T) {
	t.Parallel()
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, solid(40, 30), nil); err != nil {
		t.Fatal(err)
	}
	pngData := encodePNG(t, solid(40, 30))
	for _, c := range []struct{ name, data, mime string }{
		{"a.png", pngData, "image/png"}, {"b.JPG", jpg.String(), "image/jpeg"}, {"c.jpeg", jpg.String(), "image/jpeg"},
	} {
		s, files := newImageSession(t)
		s.put(t, c.name, c.data)
		o, img := readImage(t, s, files, c.name)
		if string(img.data) != c.data || img.mime != c.mime {
			t.Errorf("%s: re-encoded or mime %s", c.name, img.mime)
		}
		if got := text(o); !strings.HasPrefix(got, "Read image: ") || !strings.HasSuffix(got, c.name+" (40x30, "+
			fmt.Sprintf("%dB", len(c.data))+")") {
			t.Errorf("%s: summary %q", c.name, got)
		}
		if o.File == nil {
			t.Errorf("%s: no file state", c.name)
		}
	}
}

// Old TestReadImageScalesLargeImageAndExplainsCoordinates; plan MP-22b:
// 3000x1000 is shown at 2000 wide and the summary maps coordinates back.
func TestReadImageScalesToLongestSide(t *testing.T) {
	for _, c := range []struct {
		w, h, wantW, wantH int
		note               string
	}{
		{3000, 1000, 2000, 666, "[Image: original 3000x1000, displayed at 2000x666. Multiply coordinates by 1.50 to map to original image.]"},
		{300, 3000, 200, 2000, "[Image: original 300x3000, displayed at 200x2000. Multiply coordinates by 1.50 to map to original image.]"},
	} {
		s, files := newImageSession(t)
		s.put(t, "shot.png", encodePNG(t, solid(c.w, c.h)))
		o, img := readImage(t, s, files, "shot.png")
		if img.w != c.wantW || img.h != c.wantH {
			t.Fatalf("%dx%d scaled to %dx%d", c.w, c.h, img.w, img.h)
		}
		if !strings.Contains(text(o), c.note) {
			t.Fatalf("summary %q", text(o))
		}
	}
}

// Old TestReadImageRecompressesOverBudget: over 512 KB falls back to JPEG.
func TestReadImageRecompressesOverBudget(t *testing.T) {
	data := encodePNG(t, noise(1200, 900))
	if len(data) <= app.MaxImageBytes {
		t.Fatalf("fixture is %d bytes, within the budget", len(data))
	}
	s, files := newImageSession(t)
	s.put(t, "noise.png", data)
	_, img := readImage(t, s, files, "noise.png")
	if len(img.data) > app.MaxImageBytes || img.mime != "image/jpeg" {
		t.Fatalf("%d bytes as %s", len(img.data), img.mime)
	}
}

// Old TestReadImageConvertsGIFAndWebPToPNG (GIF half): a GIF becomes PNG,
// an animated one its first frame, without a coordinate note.
func TestReadImageConvertsGIFToPNG(t *testing.T) {
	t.Parallel()
	pal := []color.Color{color.Black, color.White}
	anim := &gif.GIF{Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 5, 4), pal),
		image.NewPaletted(image.Rect(0, 0, 5, 4), pal)}, Delay: []int{0, 0}}
	var g bytes.Buffer
	if err := gif.EncodeAll(&g, anim); err != nil {
		t.Fatal(err)
	}
	s, files := newImageSession(t)
	s.put(t, "a.gif", g.String())
	o, img := readImage(t, s, files, "a.gif")
	if img.mime != "image/png" || img.w != 5 || img.h != 4 || strings.Contains(text(o), "[Image:") {
		t.Fatalf("mime %s %dx%d, summary %q", img.mime, img.w, img.h, text(o))
	}
}

// webp3x2 is a 3x2 lossless WebP (910e189 internal/tools/read_image_test.go:21-22).
const webp3x2 = "524946461c000000574542505650384c0f0000002f024000100710fd8f020622a2ff0100"

// Old TestReadImageConvertsGIFAndWebPToPNG (WebP half): a WebP becomes PNG
// without a coordinate note.
func TestReadImageConvertsWebPToPNG(t *testing.T) {
	t.Parallel()
	webp, _ := hex.DecodeString(webp3x2)
	s, files := newImageSession(t)
	s.put(t, "a.webp", string(webp))
	o, img := readImage(t, s, files, "a.webp")
	if img.mime != "image/png" || img.w != 3 || img.h != 2 || strings.Contains(text(o), "[Image:") {
		t.Fatalf("mime %s %dx%d, summary %q", img.mime, img.w, img.h, text(o))
	}
}

// Old TestReadImageWithoutExtensionIsSniffed and ...IgnoresOffsetAndLimit:
// an image without an extension is read whole, past the text size limit,
// and offset and limit do not apply.
func TestReadImageSniffedAndWhole(t *testing.T) {
	big := encodePNG(t, noise(400, 300))
	s, files := newImageSession(t)
	s.put(t, "screenshot", big)
	readImage(t, s, files, "screenshot")
	s.put(t, "a.png", encodePNG(t, solid(8, 8)))
	o := s.call(t, app.ToolReadFile, args("file_path", "a.png", "offset", 5, "limit", 1))
	if o.IsError || len(o.Result.Parts) != 2 {
		t.Fatalf("offset/limit broke an image read: %s", text(o))
	}
}
