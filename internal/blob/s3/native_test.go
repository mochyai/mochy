package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
)

func declare(b []byte, contentType string) blob.PutOpts {
	return blob.PutOpts{ContentType: contentType, Size: int64(len(b)), SHA256: sha256.Sum256(b)}
}

func put(t *testing.T, s *Store, key string, b []byte) {
	t.Helper()
	if _, err := s.Put(t.Context(), key, bytes.NewReader(b), declare(b, "text/markdown")); err != nil {
		t.Fatalf("Put(%q): %v", key, err)
	}
}

func signedPath(t *testing.T, s *Store, key string, o blob.SignOpts) *url.URL {
	t.Helper()
	sg, err := s.SignedURL(t.Context(), key, o)
	if err != nil {
		t.Fatalf("SignedURL %s %q: %v", o.Method, key, err)
	}
	u, err := url.Parse(sg.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// TestPrefixReachesEveryCall: with prefix= in the blob URL, every request the provider sends names the key under the prefix,
// including the delete and both signed URLs, and List hands keys back
// without it. Before, a prefixed bucket handed out the base client, so the
// conditional delete and the presigned URLs used the bare key: a memory
// delete removed another object or nothing.
func TestPrefixReachesEveryCall(t *testing.T) {
	f, endpoint := newFake(t)
	s := fakeStore(t, endpoint, "p/", "")
	ctx := t.Context()
	body := []byte("note")
	put(t, s, "note.md", body)
	if _, err := s.Stat(ctx, "note.md"); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	rc, _, err := s.Get(ctx, "note.md", blob.GetOpts{Offset: 1, Length: 2})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "ot" {
		t.Fatalf("Get range = %q, want %q", got, "ot")
	}
	var listed []string
	for e, err := range s.List(ctx, "no") {
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		listed = append(listed, e.Key)
	}
	if !slices.Equal(listed, []string{"note.md"}) {
		t.Fatalf("List = %v, want [note.md]: keys come back without the prefix", listed)
	}
	get := signedPath(t, s, "note.md", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute})
	putURL := signedPath(t, s, "new.md", blob.SignOpts{Method: http.MethodPut, TTL: time.Minute,
		ContentType: "text/markdown", Size: 4, SHA256: sha256.Sum256(body)})
	if err := s.Delete(ctx, "note.md"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	for name, u := range map[string]*url.URL{"signed GET": get, "signed PUT": putURL} {
		want := map[string]string{"signed GET": "/bkt/p/note.md", "signed PUT": "/bkt/p/new.md"}[name]
		if u.Path != want {
			t.Errorf("%s path %q, want %q", name, u.Path, want)
		}
	}
	for _, r := range f.requests() {
		method, rest, _ := strings.Cut(r, " ")
		path, _, _ := strings.Cut(rest, " ")
		if method == http.MethodGet && path == "/bkt" {
			continue // the listing names the prefix in its query, checked by List's result
		}
		if !strings.HasPrefix(path, "/bkt/p/") {
			t.Errorf("request %q names a key outside the prefix", r)
		}
	}
	if !slices.Contains(f.requests(), "DELETE /bkt/p/note.md") {
		t.Errorf("requests %q lack the delete of /bkt/p/note.md", f.requests())
	}
	if !slices.Contains(f.requests(), "PUT /bkt/p/note.md") {
		t.Errorf("requests %q lack the put of /bkt/p/note.md", f.requests())
	}
}

// TestPresignEndpoint: with a presign endpoint, signed URLs name the public
// host while every call of the provider's own goes to the internal
// endpoint. The presign client is a clone of the main client's options, so
// it signs with the same credentials and region. Before, presigned URLs
// carried the Docker-internal address that neither browsers nor model
// vendors can open.
func TestPresignEndpoint(t *testing.T) {
	internal, internalURL := newFake(t)
	public, publicURL := newFake(t)
	s := fakeStore(t, internalURL, "", publicURL)
	if !s.Capabilities().PublicURLReachable {
		t.Fatal("PublicURLReachable = false with a presign endpoint")
	}
	body := []byte("img")
	put(t, s, "a/img.png", body)
	pub, _ := url.Parse(publicURL)
	for _, o := range []blob.SignOpts{
		{Method: http.MethodGet, TTL: time.Minute},
		{Method: http.MethodPut, TTL: time.Minute, ContentType: "image/png", Size: 3, SHA256: sha256.Sum256(body)},
	} {
		u := signedPath(t, s, "a/img.png", o)
		if u.Host != pub.Host || u.Path != "/bkt/a/img.png" {
			t.Errorf("signed %s URL %s, want host %s path /bkt/a/img.png", o.Method, u, pub.Host)
		}
		if !strings.Contains(u.Query().Get("X-Amz-Credential"), "/us-east-1/s3/") {
			t.Errorf("signed %s URL credential scope %q, want the main client's region", o.Method, u.Query().Get("X-Amz-Credential"))
		}
	}
	if got := public.requests(); len(got) != 0 {
		t.Errorf("the provider sent %q to the public endpoint", got)
	}
	if got := internal.requests(); !slices.Contains(got, "PUT /bkt/a/img.png") ||
		!slices.Contains(got, "HEAD /bkt/a/img.png") {
		t.Errorf("internal endpoint saw %q, want the put and the signed GET's head", got)
	}

	plain := fakeStore(t, internalURL, "", "")
	if plain.Capabilities().PublicURLReachable {
		t.Fatal("PublicURLReachable = true without a presign endpoint")
	}
	in, _ := url.Parse(internalURL)
	if u := signedPath(t, plain, "a/img.png", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute}); u.Host != in.Host {
		t.Errorf("signed URL without a presign endpoint names %s, want the blob URL's %s", u.Host, in.Host)
	}
}

// TestPutOutcome: transient 5xx failures retry and digest refusals map to ErrMismatch.
func TestPutOutcome(t *testing.T) {
	const failed = http.StatusInternalServerError
	tests := []struct {
		name   string
		script []scripted
		want   error
		puts   int
	}{
		{"failure then written", []scripted{{failed, "InternalError"}}, nil, 2},
		{"digest refused", []scripted{{http.StatusBadRequest, "BadDigest"}}, blob.ErrMismatch, 1},
		{"checksum refused", []scripted{{http.StatusBadRequest, "XAmzContentChecksumMismatch"}}, blob.ErrMismatch, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, endpoint := newFake(t)
			f.script = tt.script
			s := fakeStore(t, endpoint, "", "")
			b := []byte("body")
			_, err := s.Put(t.Context(), "k", bytes.NewReader(b), declare(b, "text/plain"))
			switch {
			case tt.want == nil && err != nil:
				t.Fatalf("Put = %v, want nil", err)
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Fatalf("Put = %v, want %v", err, tt.want)
			}
			if n := len(f.requests()); n != tt.puts {
				t.Fatalf("sent %d requests %q, want %d", n, f.requests(), tt.puts)
			}
		})
	}
}

// TestWritesOmitIfNoneMatch verifies that single Put, multipart Put, and
// declared presigned PUT never send If-None-Match so stores without
// conditional writes accept them.
func TestWritesOmitIfNoneMatch(t *testing.T) {
	f, endpoint := newFake(t)
	f.rejectConditional = true
	s := fakeStore(t, endpoint, "", "")
	ctx := t.Context()

	small := []byte("hello")
	put(t, s, "small.txt", small)

	large := bytes.Repeat([]byte("0123456789abcdef"), (multipartThreshold+16)/16)
	if _, err := s.Put(ctx, "large.bin", bytes.NewReader(large), declare(large, "application/octet-stream")); err != nil {
		t.Fatalf("multipart Put: %v", err)
	}
	if info, err := s.Stat(ctx, "large.bin"); err != nil || info.Size != int64(len(large)) {
		t.Fatalf("Stat(large.bin) = %+v, %v", info, err)
	}

	sg, err := s.SignedURL(ctx, "signed.png", blob.SignOpts{
		Method: http.MethodPut, TTL: time.Minute,
		ContentType: "image/png", Size: int64(len(small)), SHA256: sha256.Sum256(small),
	})
	if err != nil {
		t.Fatalf("SignedURL PUT: %v", err)
	}
	if sg.Headers.Get("If-None-Match") != "" {
		t.Fatalf("SignedURL PUT included If-None-Match header: %v", sg.Headers)
	}
	if status := sendSigned(t, sg, small); status/100 != 2 {
		t.Fatalf("signed PUT status %d", status)
	}
	for _, r := range f.requests() {
		if strings.Contains(r, "if-none-match") {
			t.Fatalf("request %q carried If-None-Match", r)
		}
	}
}

// TestMismatchSendsNothing: a body that does not match its declaration is
// ErrMismatch before any byte leaves, so nothing can be created.
func TestMismatchSendsNothing(t *testing.T) {
	f, endpoint := newFake(t)
	s := fakeStore(t, endpoint, "", "")
	b := []byte("body")
	for name, o := range map[string]blob.PutOpts{
		"sha256":  {ContentType: "text/plain", Size: 4},
		"longer":  declare(b[:3], "text/plain"),
		"shorter": {ContentType: "text/plain", Size: 5, SHA256: sha256.Sum256(b)},
	} {
		if _, err := s.Put(t.Context(), "k", bytes.NewReader(b), o); !errors.Is(err, blob.ErrMismatch) {
			t.Errorf("%s: Put = %v, want ErrMismatch", name, err)
		}
	}
	if _, err := s.Put(t.Context(), "k", bytes.NewReader(b), blob.PutOpts{Size: -1}); !errors.Is(err, blob.ErrMismatch) {
		t.Errorf("negative size: Put = %v, want ErrMismatch", err)
	}
	if got := f.requests(); len(got) != 0 {
		t.Fatalf("mismatched puts sent %q", got)
	}
}

// TestNewChecksPresignEndpoint: a presign endpoint the SDK cannot use fails
// at open, not at the first signature.
func TestNewChecksPresignEndpoint(t *testing.T) {
	_, err := New(context.Background(), Config{URL: "s3://bkt?region=us-east-1", PresignEndpoint: "oss.example.com"})
	if err == nil || !strings.Contains(err.Error(), "presign endpoint") {
		t.Fatalf("New = %v, want a presign endpoint error", err)
	}
}

// TestListPagesPastTheFirstThousand (old TestBlobStoreList_NoTruncationAndMD5):
// the service answers a listing 1000 keys at a time. List follows the
// continuation token to the end, so every key under the prefix comes back
// once, in order, with its size; keys outside the prefix, even ones that
// sort among them, do not.
func TestListPagesPastTheFirstThousand(t *testing.T) {
	f, endpoint := newFake(t)
	s := fakeStore(t, endpoint, "", "")
	const n = 2*listPage + 500
	f.mu.Lock()
	for i := range n {
		f.objs[fmt.Sprintf("bkt/in/%05d", i)] = fakeObject{body: make([]byte, i%7)}
	}
	f.objs["bkt/in"] = fakeObject{body: []byte("x")}       // sorts before the prefix's keys, not under "in/"
	f.objs["bkt/io/00000"] = fakeObject{body: []byte("y")} // sorts after them
	f.mu.Unlock()
	var got []blob.ListEntry
	for e, err := range s.List(t.Context(), "in/") {
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		got = append(got, e)
	}
	if len(got) != n {
		t.Fatalf("List returned %d keys, want %d: it stopped at a page", len(got), n)
	}
	for i, e := range got {
		if want := fmt.Sprintf("in/%05d", i); e.Key != want || e.Size != int64(i%7) {
			t.Fatalf("entry %d is %+v, want %s with size %d", i, e, want, i%7)
		}
	}
	lists := 0
	for _, r := range f.requests() {
		if strings.HasPrefix(r, "GET /bkt") {
			lists++
		}
	}
	if lists != 3 {
		t.Fatalf("%d list requests for %d keys, want 3 pages", lists, n)
	}
}

func TestNativeReadStatusErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bkt/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/bkt/denied":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	s := fakeStore(t, ts.URL, "", "")
	ctx := t.Context()

	if _, err := s.Stat(ctx, "missing"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Stat 404 = %v, want blob.ErrNotFound", err)
	}
	if _, _, err := s.Get(ctx, "missing", blob.Whole); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Get 404 = %v, want blob.ErrNotFound", err)
	}
	if _, err := s.Stat(ctx, "denied"); err == nil || errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Stat 403 = %v, want non-ErrNotFound error", err)
	}
	if _, _, err := s.Get(ctx, "denied", blob.Whole); err == nil || errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Get 403 = %v, want non-ErrNotFound error", err)
	}
}

// TestRangeGetAvoidsHeadObject verifies that normal byte-range Get calls issue
// a single GetObject without a preceding HeadObject, reject overlong ranges
// with ErrInvalidRange, accept exact-EOF spans, and reject negative offsets
// with zero HTTP requests.
func TestRangeGetAvoidsHeadObject(t *testing.T) {
	f, endpoint := newFake(t)
	s := fakeStore(t, endpoint, "p/", "")
	ctx := t.Context()
	body := []byte("0123456789")
	put(t, s, "range.txt", body)

	before := len(f.requests())
	rc, info, err := s.Get(ctx, "range.txt", blob.GetOpts{Offset: 2, Length: 4})
	if err != nil {
		t.Fatalf("range Get: %v", err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(got) != "2345" {
		t.Fatalf("range body = %q %v, want %q", got, err, "2345")
	}
	if info.Size != int64(len(body)) || info.SHA256 != sha256.Sum256(body) {
		t.Fatalf("range info = %+v, want full object metadata", info)
	}
	reqs := f.requests()[before:]
	if len(reqs) != 1 || !strings.HasPrefix(reqs[0], "GET /bkt/p/range.txt") {
		t.Fatalf("range Get issued %q, want exactly 1 GET and 0 HEAD", reqs)
	}

	// Overlong range (S3 clamps to end of object) must be rejected with ErrInvalidRange.
	if rc, _, err := s.Get(ctx, "range.txt", blob.GetOpts{Offset: 7, Length: 5}); !errors.Is(err, blob.ErrInvalidRange) {
		if rc != nil {
			rc.Close()
		}
		t.Fatalf("overlong range Get = %v, want ErrInvalidRange", err)
	}

	// Exact EOF returns empty reader with full object Info.
	rc, info, err = s.Get(ctx, "range.txt", blob.GetOpts{Offset: int64(len(body)), Length: -1})
	if err != nil {
		t.Fatalf("EOF range Get: %v", err)
	}
	got, _ = io.ReadAll(rc)
	rc.Close()
	if len(got) != 0 || info.Size != int64(len(body)) {
		t.Fatalf("EOF range = %q info=%+v", got, info)
	}

	// Negative offset fails before any HTTP request.
	beforeNeg := len(f.requests())
	if rc, _, err := s.Get(ctx, "range.txt", blob.GetOpts{Offset: -1, Length: 2}); !errors.Is(err, blob.ErrInvalidRange) {
		if rc != nil {
			rc.Close()
		}
		t.Fatalf("negative offset Get = %v, want ErrInvalidRange", err)
	}
	if len(f.requests()) != beforeNeg {
		t.Fatalf("negative offset sent %q", f.requests()[beforeNeg:])
	}
}

// TestPrefixWithoutSlashPreventsSiblingLeak verifies that configuring
// prefix=tenant-a without a trailing slash normalizes to tenant-a/ so List
// never leaks objects from a sibling tenant-ab/ prefix.
func TestPrefixWithoutSlashPreventsSiblingLeak(t *testing.T) {
	f, endpoint := newFake(t)
	sA := fakeStore(t, endpoint, "tenant-a", "")
	sAB := fakeStore(t, endpoint, "tenant-ab", "")
	ctx := t.Context()

	if sA.Prefix() != "tenant-a/" {
		t.Fatalf("Prefix() = %q, want %q", sA.Prefix(), "tenant-a/")
	}
	put(t, sA, "mine.txt", []byte("a"))
	put(t, sAB, "secret.txt", []byte("ab"))
	_ = f

	var keys []string
	for e, err := range sA.List(ctx, "") {
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		keys = append(keys, e.Key)
	}
	if !slices.Equal(keys, []string{"mine.txt"}) {
		t.Fatalf("tenant-a List = %v, want [mine.txt]", keys)
	}
}

// TestSignedGetContentTypeSkipsHeadObject verifies that SignedURL(GET) with a
// non-empty ContentType computes response headers in CPU without sending any
// HeadObject request, while empty ContentType still sends exactly 1 HeadObject.
func TestSignedGetContentTypeSkipsHeadObject(t *testing.T) {
	f, endpoint := newFake(t)
	s := fakeStore(t, endpoint, "p/", "")
	ctx := t.Context()

	img := []byte("png-bytes")
	if _, err := s.Put(ctx, "img.png", bytes.NewReader(img), declare(img, "image/png")); err != nil {
		t.Fatalf("Put img.png: %v", err)
	}
	page := []byte("<h1>hi</h1>")
	if _, err := s.Put(ctx, "page.html", bytes.NewReader(page), declare(page, "text/html")); err != nil {
		t.Fatalf("Put page.html: %v", err)
	}
	doc := []byte("# doc")
	if _, err := s.Put(ctx, "notes.md", bytes.NewReader(doc), declare(doc, "text/markdown")); err != nil {
		t.Fatalf("Put notes.md: %v", err)
	}

	beforeExplicit := len(f.requests())
	for _, tc := range []struct {
		name, key string
		opts      blob.SignOpts
		wantCT    string
		wantDisp  string
	}{
		{
			name:     "inline image",
			key:      "img.png",
			opts:     blob.SignOpts{Method: http.MethodGet, TTL: time.Minute, ContentType: "image/png"},
			wantCT:   "image/png",
			wantDisp: "inline",
		},
		{
			name:     "attachment image",
			key:      "img.png",
			opts:     blob.SignOpts{Method: http.MethodGet, TTL: time.Minute, ContentType: "image/png", Filename: "pic.png", Attachment: true},
			wantCT:   "image/png",
			wantDisp: `attachment; filename=pic.png`,
		},
		{
			name:     "unsafe html forced to attachment",
			key:      "page.html",
			opts:     blob.SignOpts{Method: http.MethodGet, TTL: time.Minute, ContentType: "text/html", Filename: "page.html"},
			wantCT:   "application/octet-stream",
			wantDisp: `attachment; filename=page.html`,
		},
		{
			name:     "unsafe markdown forced to attachment",
			key:      "notes.md",
			opts:     blob.SignOpts{Method: http.MethodGet, TTL: time.Minute, ContentType: "text/markdown", Filename: "notes.md"},
			wantCT:   "application/octet-stream",
			wantDisp: `attachment; filename=notes.md`,
		},
	} {
		u := signedPath(t, s, tc.key, tc.opts)
		q := u.Query()
		if gotCT := q.Get("response-content-type"); gotCT != tc.wantCT {
			t.Errorf("%s: response-content-type = %q, want %q", tc.name, gotCT, tc.wantCT)
		}
		if gotDisp := q.Get("response-content-disposition"); gotDisp != tc.wantDisp {
			t.Errorf("%s: response-content-disposition = %q, want %q", tc.name, gotDisp, tc.wantDisp)
		}
	}
	if reqs := f.requests()[beforeExplicit:]; len(reqs) != 0 {
		t.Fatalf("SignedURL(GET) with explicit ContentType sent %q, want 0 requests", reqs)
	}

	beforeEmpty := len(f.requests())
	u := signedPath(t, s, "img.png", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute})
	if got := u.Query().Get("response-content-type"); got != "image/png" {
		t.Fatalf("empty ContentType fallback response-content-type = %q, want image/png", got)
	}
	reqs := f.requests()[beforeEmpty:]
	if len(reqs) != 1 || reqs[0] != "HEAD /bkt/p/img.png" {
		t.Fatalf("SignedURL(GET) with empty ContentType sent %q, want exactly 1 HEAD", reqs)
	}
}
