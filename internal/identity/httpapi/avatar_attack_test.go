package httpapi_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/identity/httpapi"
	"github.com/mochyai/mochy/internal/identity/httpmw"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// part is one multipart field of an upload.
type part struct {
	field, declared string // declared is the part's Content-Type header
	data            []byte
}

func uploadParts(t *testing.T, h http.Handler, sub string, parts ...part) (code int, body string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, p := range parts {
		hdr := textproto.MIMEHeader{}
		hdr.Set("Content-Disposition", `form-data; name="`+p.field+`"; filename="avatar"`)
		hdr.Set("Content-Type", p.declared)
		w, err := mw.CreatePart(hdr)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(p.data)
	}
	mw.Close()
	w := do(h, http.MethodPost, "/user/avatar", sub, &b, mw.FormDataContentType())
	return w.Code, w.Body.String()
}

func padded(head []byte, n int) []byte {
	return append(bytes.Clone(head), make([]byte, n-len(head))...)
}

func storedAvatar(h http.Handler, sub string) (code int, ct, nosniff, body string) {
	w := do(h, http.MethodGet, "/user/"+sub+"/avatar", sub, nil, "")
	return w.Code, w.Header().Get("Content-Type"), w.Header().Get("X-Content-Type-Options"), w.Body.String()
}

// What is stored is typed from its bytes, never from what the part or the
// extension claims: a page declared as image/png is refused, and the
// avatar read back carries the sniffed type with nosniff.
func TestAvatarTypeComesFromTheBytes(t *testing.T) {
	html := []byte("<!doctype html><script>alert(1)</script>")
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
	h, _ := env(t)
	for name, data := range map[string][]byte{"html": html, "svg": svg} {
		if code, body := uploadParts(t, h, "u2", part{"file", "image/png", data}); code != http.StatusBadRequest {
			t.Fatalf("%s declared as image/png: %d %s; want 400", name, code, body)
		}
	}
	if code, _, _, _ := storedAvatar(h, "u2"); code != http.StatusNotFound {
		t.Fatalf("a refused upload left an avatar: %d", code)
	}

	// The type is read from the leading bytes only, so a PNG head followed
	// by markup is a png to this route; it is served as one and nosniff
	// stops a browser from treating it as anything else.
	mixed := append(bytes.Clone(png), html...)
	if code, body := uploadParts(t, h, "u2", part{"file", "text/html", mixed}); code != http.StatusOK {
		t.Fatalf("png head, html tail: %d %s", code, body)
	}
	if code, ct, nosniff, body := storedAvatar(h, "u2"); code != http.StatusOK || ct != "image/png" ||
		nosniff != "nosniff" || body != string(mixed) {
		t.Fatalf("read back: %d %q %q", code, ct, nosniff)
	}
}

// The size limit is 5 MiB exactly: that many bytes are kept, one more is
// refused and stores nothing.
func TestAvatarSizeBoundary(t *testing.T) {
	const limit = 5 << 20
	h, _ := env(t)
	if code, body := uploadParts(t, h, "u2", part{"file", "image/png", padded(png, limit+1)}); code != http.StatusBadRequest {
		t.Fatalf("5 MiB + 1 byte: %d %s; want 400", code, body)
	}
	if code, _, _, _ := storedAvatar(h, "u2"); code != http.StatusNotFound {
		t.Fatalf("a refused upload left an avatar: %d", code)
	}
	if code, body := uploadParts(t, h, "u2", part{"file", "image/png", padded(png, limit)}); code != http.StatusOK {
		t.Fatalf("exactly 5 MiB: %d %s; want 200", code, body)
	}
	if code, _, _, body := storedAvatar(h, "u2"); code != http.StatusOK || len(body) != limit {
		t.Fatalf("read back %d, %d bytes", code, len(body))
	}
}

// Only the first "file" field is read, and it is the one that was checked:
// an image behind a page, or a page behind an image, never changes what is
// judged or stored.
func TestAvatarFirstFileFieldDecides(t *testing.T) {
	page := part{"file", "text/html", []byte("<html><script>x</script>")}
	image := part{"file", "image/png", png}
	h, _ := env(t)
	if code, body := uploadParts(t, h, "u2", page, image); code != http.StatusBadRequest {
		t.Fatalf("page first: %d %s; want 400", code, body)
	}
	if code, _, _, _ := storedAvatar(h, "u2"); code != http.StatusNotFound {
		t.Fatalf("a refused upload left an avatar: %d", code)
	}
	if code, body := uploadParts(t, h, "u2", image, page); code != http.StatusOK {
		t.Fatalf("image first: %d %s; want 200", code, body)
	}
	if code, ct, _, body := storedAvatar(h, "u2"); code != http.StatusOK || ct != "image/png" || body != string(png) {
		t.Fatalf("read back %d %q %q; want the first field's bytes", code, ct, body)
	}
	if code, body := uploadParts(t, h, "u2", part{"avatar", "image/png", png}); code != http.StatusBadRequest {
		t.Fatalf("a field not named file: %d %s; want 400", code, body)
	}
}

// An avatar is read by a plain subject id; anything that could name a
// path, another route or a different row finds nothing.
func TestAvatarReadRefusesMalformedIDs(t *testing.T) {
	h, _ := env(t)
	if code, body := uploadParts(t, h, "u2", part{"file", "image/png", png}); code != http.StatusOK {
		t.Fatalf("upload: %d %s", code, body)
	}
	for _, id := range []string{"u2%2F..", "..%2Fu2", "%2e%2e", "u2%00", "u2%20", "u2;x", "u%C3%A9", "u2/x", ".", ""} {
		w := do(h, http.MethodGet, "/user/"+id+"/avatar", "boss", nil, "")
		if w.Code == http.StatusOK || bytes.Contains(w.Body.Bytes(), png) {
			t.Errorf("id %q: %d %q; want no avatar", id, w.Code, w.Body)
		}
	}
}

func TestAvatarAllowsStandardOIDCSubjectCharacters(t *testing.T) {
	h, _ := env(t)
	for _, sub := range []string{"auth0|12345", "alice.smith@example.com", "urn:oidc:sub-99"} {
		if code, body := uploadParts(t, h, sub, part{"file", "image/png", png}); code != http.StatusOK {
			t.Fatalf("upload for %q: %d %s", sub, code, body)
		}
		if code, ct, _, body := storedAvatar(h, sub); code != http.StatusOK || ct != "image/png" || body != string(png) {
			t.Fatalf("read back for %q: %d %q", sub, code, ct)
		}
	}
}

type trackingCloser struct {
	io.Reader
	closed atomic.Bool
}

func (c *trackingCloser) Close() error {
	c.closed.Store(true)
	return nil
}

type unsafeAvatarFiles struct {
	ct     string
	closer *trackingCloser
}

func (u *unsafeAvatarFiles) Put(context.Context, kernel.OwnerID, string, []byte) (domain.FileKey, error) {
	return ".profile/unsafe", nil
}

func (u *unsafeAvatarFiles) Open(context.Context, kernel.OwnerID, domain.FileKey) (io.ReadCloser, string, error) {
	return u.closer, u.ct, nil
}

func (u *unsafeAvatarFiles) Delete(context.Context, kernel.OwnerID, domain.FileKey) error { return nil }

func TestGetAvatarRefusesDisallowedStoredMIMEAndClosesBody(t *testing.T) {
	for _, ct := range []string{"text/html", "image/svg+xml", ""} {
		t.Run(ct, func(t *testing.T) {
			accts := &accounts{rows: map[domain.SubjectRef]domain.Account{}, ver: map[domain.SubjectRef]uint64{}}
			ref := domain.SubjectRef{Issuer: issuer, Subject: "u2"}
			acc, ev, err := domain.Register(ref, "own-u2", "Name u2")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := acc.SetAvatar(".profile/unsafe"); err != nil {
				t.Fatal(err)
			}
			_ = accts.Create(context.Background(), acc, ev)
			rc := &trackingCloser{Reader: bytes.NewReader([]byte("<script>alert(1)</script>"))}
			svc := app.NewService(app.Config{
				Accounts: accts,
				Sessions: noSessions{},
				Feed:     noFeed{},
				Clock:    logicalclock.New(time.Unix(0, 0)),
			})
			profiles := app.NewProfiles(accts, &unsafeAvatarFiles{ct: ct, closer: rc}, slog.Default())
			_, routes := httpapi.New(profiles).AccountRoutes()
			h := httpmw.Middleware(provider{}, svc)(routes)

			w := do(h, http.MethodGet, "/user/u2/avatar", "u2", nil, "")
			if w.Code != http.StatusNotFound {
				t.Fatalf("stored %q: code = %d body = %q, want 404", ct, w.Code, w.Body.String())
			}
			if !rc.closed.Load() {
				t.Fatalf("stored %q: avatar body reader was not closed on MIME refusal", ct)
			}
		})
	}
}
