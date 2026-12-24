package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest"
	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

// errAckDropped is what the caller sees when the response of a committed
// write is lost on the way back.
var errAckDropped = errors.New("test: response dropped after the write committed")

// dropAcks loses the response of every create that committed: a PutObject
// or CompleteMultipartUpload answered 2xx. The write is done; the caller
// only sees a transport error, as when a proxy drops the reply.
type dropAcks struct{ next aws.HTTPClient }

func (d dropAcks) Do(r *http.Request) (*http.Response, error) {
	resp, err := d.next.Do(r)
	if err != nil {
		return resp, err
	}
	q := r.URL.Query()
	create := r.Method == http.MethodPut && !q.Has("partNumber") || r.Method == http.MethodPost && q.Has("uploadId")
	if create && resp.StatusCode/100 == 2 {
		resp.Body.Close()
		return nil, errAckDropped
	}
	return resp, nil
}

var plainClient = &http.Client{Transport: &http.Transport{Proxy: nil}}

func TestMain(m *testing.M) { os.Exit(s3server.Main(m)) }

// TestContract runs the blob contract on a real object store. Every subject
// is a fresh prefix of one bucket, so the whole suite also runs through
// the prefix.
func TestContract(t *testing.T) {
	srv := s3server.Start(t)
	srv.Bucket(t, "contract")
	n := 0
	blobtest.Run(t, func(t *testing.T) blobtest.Subject {
		n++
		u := srv.URL("contract", fmt.Sprintf("s%d/", n))
		st, err := New(t.Context(), Config{URL: u})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		lost, err := newStore(t.Context(), Config{URL: u}, func(c aws.HTTPClient) aws.HTTPClient { return dropAcks{c} })
		if err != nil {
			t.Fatalf("newStore: %v", err)
		}
		return blobtest.Subject{Store: st, AckLost: lost, Client: plainClient, UnlistedUnderObject: minioNested,
			NotApplicable: contract.NotApplicable{"OwnHandler": ownHandler, "CreateOnly": noConditionalCreate}}
	})
}

// minioNested is MinIO's one departure from S3 the contract meets: it
// stores an object per directory level, so with "a" present "a/b" is kept
// and readable but not listed. No consumer names a key under another
// object's key (files, capture and memory mint fixed-depth keys).
const minioNested = "MinIO lists no key under another object's key"

// ownHandler: the object store serves signed URLs, not this provider.
const ownHandler = "the object store serves the signed URLs; their headers are its own"

// noConditionalCreate: S3 writes omit If-None-Match for broad S3-compatible
// store support; callers bind each key to one content digest before Put.
const noConditionalCreate = "S3 provider omits If-None-Match for broad S3-compatible store support"

// TestContractOnEndpoint runs the contract, with no MinIO exception, on
// the bucket BLOBTEST_S3_URL names (a blob URL; credentials from the AWS
// chain), signing at BLOBTEST_S3_PRESIGN_ENDPOINT when set: the check of a
// real store before it is deployed, since a single MinIO node never answers
// the 409 a busy AWS bucket does. Its objects go under a fresh prefix and
// are deleted after.
func TestContractOnEndpoint(t *testing.T) {
	raw := os.Getenv("BLOBTEST_S3_URL")
	if raw == "" {
		t.Skip("BLOBTEST_S3_URL is not set; the contract runs on MinIO in TestContract")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("BLOBTEST_S3_URL does not parse: %v", redact(err))
	}
	q := u.Query()
	run := q.Get("prefix") + fmt.Sprintf("blobtest-%d/", time.Now().UnixNano())
	presign := os.Getenv("BLOBTEST_S3_PRESIGN_ENDPOINT")
	n := 0
	blobtest.Run(t, func(t *testing.T) blobtest.Subject {
		n++
		q.Set("prefix", fmt.Sprintf("%ss%d/", run, n))
		u.RawQuery = q.Encode()
		cfg := Config{URL: u.String(), PresignEndpoint: presign}
		st, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		lost, err := newStore(t.Context(), cfg, func(c aws.HTTPClient) aws.HTTPClient { return dropAcks{c} })
		if err != nil {
			t.Fatalf("newStore: %v", err)
		}
		t.Cleanup(func() {
			for e, err := range st.List(context.Background(), "") {
				if err == nil {
					_ = st.Delete(context.Background(), e.Key)
				}
			}
		})
		return blobtest.Subject{Store: st, AckLost: lost, NotApplicable: contract.NotApplicable{"OwnHandler": ownHandler, "CreateOnly": noConditionalCreate}}
	})
}

// TestPrefixOnMinIO: under prefix= every object, the multipart one and the
// signed upload included, sits at prefix+key in the bucket, and the
// prefixed store neither sees nor deletes the objects beside it.
func TestPrefixOnMinIO(t *testing.T) {
	srv := s3server.Start(t)
	srv.Bucket(t, "prefixed")
	ctx := t.Context()
	raw, err := New(ctx, Config{URL: srv.URL("prefixed", "")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(ctx, Config{URL: srv.URL("prefixed", "t/")})
	if err != nil {
		t.Fatal(err)
	}
	small, large := []byte("note"), bytes.Repeat([]byte("0123456789abcdef"), blobtest.LargeSize/16)
	put(t, p, "note.md", small)
	put(t, p, "large.bin", large)
	put(t, raw, "note.md", []byte("outside"))
	sg, err := p.SignedURL(ctx, "up.md", signPut(small))
	if err != nil {
		t.Fatal(err)
	}
	if status := sendSigned(t, sg, small); status/100 != 2 {
		t.Fatalf("signed PUT status %d", status)
	}
	for key, n := range map[string]int64{"t/note.md": 4, "t/large.bin": int64(len(large)), "t/up.md": 4, "note.md": 7} {
		if info, err := raw.Stat(ctx, key); err != nil || info.Size != n {
			t.Fatalf("raw Stat(%q) = %+v, %v; want %d bytes", key, info, err, n)
		}
	}
	got := map[string]bool{}
	for e, err := range p.List(ctx, "") {
		if err != nil {
			t.Fatal(err)
		}
		got[e.Key] = true
	}
	if len(got) != 3 || !got["note.md"] || !got["large.bin"] || !got["up.md"] {
		t.Fatalf("prefixed List = %v, want note.md, large.bin, up.md", got)
	}
	gs, err := p.SignedURL(ctx, "note.md", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if body := fetch(t, gs.URL); body != "note" {
		t.Fatalf("signed GET = %q, want the prefixed object", body)
	}
	if err := p.Delete(ctx, "note.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Stat(ctx, "t/note.md"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("raw Stat(t/note.md) after the prefixed Delete = %v, want ErrNotFound", err)
	}
	if _, err := raw.Stat(ctx, "note.md"); err != nil {
		t.Fatalf("the prefixed Delete reached the object outside the prefix: %v", err)
	}
}

// TestPresignEndpointOnMinIO: signed URLs name the public endpoint, here a
// proxy in front of the store that keeps the Host the URL was signed for,
// and work through it; the provider's own calls never pass the proxy.
func TestPresignEndpointOnMinIO(t *testing.T) {
	srv := s3server.Start(t)
	srv.Bucket(t, "public")
	target, _ := url.Parse(srv.Endpoint)
	var through atomic.Int32
	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			through.Add(1)
			r.SetURL(target)
			r.Out.Host = r.In.Host
		},
		Transport: &http.Transport{Proxy: nil},
	})
	t.Cleanup(proxy.Close)
	ctx := t.Context()
	s, err := New(ctx, Config{URL: srv.URL("public", ""), PresignEndpoint: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("pixels")
	put(t, s, "img.png", body)
	if _, err := s.Stat(ctx, "img.png"); err != nil {
		t.Fatal(err)
	}
	if n := through.Load(); n != 0 {
		t.Fatalf("%d provider calls went through the public endpoint", n)
	}
	gs, err := s.SignedURL(ctx, "img.png", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gs.URL, proxy.URL+"/public/img.png?") {
		t.Fatalf("signed GET %s, want it on the public endpoint %s", gs.URL, proxy.URL)
	}
	if got := fetch(t, gs.URL); got != "pixels" {
		t.Fatalf("signed GET through the public endpoint = %q", got)
	}
	ps, err := s.SignedURL(ctx, "up.png", signPut(body))
	if err != nil {
		t.Fatal(err)
	}
	if status := sendSigned(t, ps, body); status/100 != 2 {
		t.Fatalf("signed PUT through the public endpoint: status %d", status)
	}
	if info, err := s.Stat(ctx, "up.png"); err != nil || info.SHA256 != declare(body, "").SHA256 {
		t.Fatalf("Stat(up.png) = %+v, %v", info, err)
	}
	if n := through.Load(); n != 2 {
		t.Fatalf("%d requests went through the public endpoint, want the 2 signed ones", n)
	}
}

func signPut(b []byte) blob.SignOpts {
	o := declare(b, "image/png")
	return blob.SignOpts{Method: http.MethodPut, TTL: time.Minute, ContentType: o.ContentType, Size: o.Size, SHA256: o.SHA256}
}

func sendSigned(t *testing.T, sg blob.Signed, body []byte) int {
	t.Helper()
	req, err := http.NewRequest(sg.Method, sg.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, vs := range sg.Headers {
		req.Header[k] = vs
	}
	resp, err := plainClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		t.Logf("%s %s: %d %s", sg.Method, sg.URL, resp.StatusCode, msg)
	}
	return resp.StatusCode
}

func fetch(t *testing.T, u string) string {
	t.Helper()
	resp, err := plainClient.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", u, resp.StatusCode, b)
	}
	return string(b)
}
