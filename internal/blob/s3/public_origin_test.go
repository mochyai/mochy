package s3

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
)

// Serve the SDK in memory so the tests can use both addressing styles
// without resolving a hostname or opening a listener.
type memoryEndpoint struct {
	*fakeS3
	host string
	t    *testing.T
}

func (m memoryEndpoint) Do(r *http.Request) (*http.Response, error) {
	if r.URL.Host != m.host {
		m.t.Fatalf("%s went to %s, want %s", r.Method, r.URL.Host, m.host)
	}
	if r.Body == nil {
		r.Body = http.NoBody
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestPresignPublicOrigin(t *testing.T) {
	s3server.Isolate(t)
	const origin = "https://files.example.com:8443"
	const key = "dir/雪 +%2F?#.txt"
	const escaped = "dir/%E9%9B%AA%20%2B%252F%3F%23.txt"
	for _, tt := range []struct {
		name, storageHost, params, signingEndpoint, signedBase string
	}{
		{"path style", "store.example.com:9000", "&use_path_style=true", "", "http://store.example.com:9000/root/bkt/"},
		{"virtual host", "bkt.store.example.com:9000", "", "", "http://bkt.store.example.com:9000/root/"},
		{"separate signing endpoint", "bkt.store.example.com:9000", "", "https://sign.example.com/api", "https://bkt.sign.example.com/api/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The same instant and input must produce byte-identical signatures.
			synctest.Test(t, func(t *testing.T) {
				m := memoryEndpoint{&fakeS3{objs: map[string]fakeObject{}}, tt.storageHost, t}
				open := func(public string) *Store {
					t.Helper()
					s, err := newStore(t.Context(), Config{
						URL:             "s3://bkt?region=us-east-1&endpoint=http://store.example.com:9000/root&prefix=tenant/" + tt.params,
						PresignEndpoint: tt.signingEndpoint, PresignPublicOrigin: public,
					}, func(aws.HTTPClient) aws.HTTPClient { return m })
					if err != nil {
						t.Fatal(err)
					}
					return s
				}
				plain, mapped := open(""), open(origin+"/")
				if !mapped.Capabilities().PublicURLReachable || plain.Capabilities().PublicURLReachable != (tt.signingEndpoint != "") {
					t.Fatal("unexpected public reachability")
				}
				body := []byte("note")
				put(t, mapped, key, body)
				rc, _, err := mapped.Get(t.Context(), key, blob.Whole)
				if err != nil {
					t.Fatal(err)
				}
				if err := rc.Close(); err != nil {
					t.Fatal(err)
				}
				for _, o := range []blob.SignOpts{
					{Method: http.MethodGet, TTL: time.Minute, Filename: "雪 +%?#.txt"},
					{Method: http.MethodPut, TTL: time.Minute, ContentType: "text/plain", Size: int64(len(body)), SHA256: sha256.Sum256(body)},
					{Method: http.MethodPut, TTL: time.Minute, ContentType: "text/plain", Unmeasured: true},
				} {
					k, path := key, escaped
					if o.Unmeasured {
						k = blob.StagingKey(key)
						path = k
					}
					want, err := plain.SignedURL(t.Context(), k, o)
					if err != nil {
						t.Fatal(err)
					}
					if !strings.HasPrefix(want.URL, tt.signedBase+"tenant/"+path+"?") {
						t.Fatalf("unexpected SDK path or signing host for %s", o.Method)
					}
					u, err := url.Parse(want.URL)
					if err != nil || u.Query().Get("X-Amz-Signature") == "" || u.Query().Get("X-Amz-Expires") != "60" {
						t.Fatal("missing signature or wrong expiry")
					}
					want.URL = origin + strings.TrimPrefix(want.URL, u.Scheme+"://"+u.Host)
					got, err := mapped.SignedURL(t.Context(), k, o)
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("%s (unmeasured=%t) changed more than the origin: %v", o.Method, o.Unmeasured, err)
					}
				}
				if calls := m.requests(); len(calls) != 4 || !slices.EqualFunc(calls, []string{"PUT ", "GET ", "HEAD ", "HEAD "}, strings.HasPrefix) {
					t.Fatalf("unexpected storage calls %q", calls)
				}
			})
		})
	}
}

func TestCapabilitiesPublicOrigin(t *testing.T) {
	s3server.Isolate(t)
	for _, tt := range []struct {
		name       string
		cfg        Config
		wantPublic bool
		wantOrigin string
	}{
		{
			name:       "unset",
			cfg:        Config{URL: "s3://bkt?region=us-east-1"},
			wantPublic: false,
			wantOrigin: "",
		},
		{
			name:       "virtual-hosted presign endpoint",
			cfg:        Config{URL: "s3://bkt?region=us-east-1", PresignEndpoint: "https://s3.example.com"},
			wantPublic: true,
			wantOrigin: "https://bkt.s3.example.com",
		},
		{
			name:       "path-style use_path_style",
			cfg:        Config{URL: "s3://bkt?region=us-east-1&use_path_style=true", PresignEndpoint: "https://storage.example.com:9000/root"},
			wantPublic: true,
			wantOrigin: "https://storage.example.com:9000",
		},
		{
			name:       "path-style s3ForcePathStyle",
			cfg:        Config{URL: "s3://bkt?region=us-east-1&s3ForcePathStyle=1", PresignEndpoint: "http://storage.example.com:9000"},
			wantPublic: true,
			wantOrigin: "http://storage.example.com:9000",
		},
		{
			name:       "ipv4 literal presign endpoint",
			cfg:        Config{URL: "s3://bkt?region=us-east-1", PresignEndpoint: "http://127.0.0.1:9000"},
			wantPublic: true,
			wantOrigin: "http://127.0.0.1:9000",
		},
		{
			name:       "ipv6 literal presign endpoint",
			cfg:        Config{URL: "s3://bkt?region=us-east-1", PresignEndpoint: "http://[::1]:9000"},
			wantPublic: true,
			wantOrigin: "http://[::1]:9000",
		},
		{
			name:       "presign public origin",
			cfg:        Config{URL: "s3://bkt?region=us-east-1", PresignPublicOrigin: "https://files.example.com/"},
			wantPublic: true,
			wantOrigin: "https://files.example.com",
		},
		{
			name:       "presign public origin overrides endpoint",
			cfg:        Config{URL: "s3://bkt?region=us-east-1", PresignEndpoint: "https://s3.example.com", PresignPublicOrigin: "https://files.example.com:8443/"},
			wantPublic: true,
			wantOrigin: "https://files.example.com:8443",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(t.Context(), tt.cfg)
			if err != nil {
				t.Fatal(err)
			}
			caps := s.Capabilities()
			if caps.PublicURLReachable != tt.wantPublic {
				t.Fatalf("PublicURLReachable = %v, want %v", caps.PublicURLReachable, tt.wantPublic)
			}
			if caps.PublicOrigin != tt.wantOrigin {
				t.Fatalf("PublicOrigin = %q, want %q", caps.PublicOrigin, tt.wantOrigin)
			}
		})
	}
}
