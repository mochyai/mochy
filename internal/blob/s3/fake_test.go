package s3

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
)

// fakeS3 is a path-style S3 endpoint with enough of PutObject, HeadObject,
// GetObject, DeleteObject and ListObjectsV2 to see which paths and headers
// the provider sends. It records every request.
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string]fakeObject // by "bucket/key"
	reqs []string              // "METHOD path [if-none-match]"
	// rejectConditional answers any request carrying If-None-Match with 501.
	rejectConditional bool
	// script answers the next PUTs in turn with these statuses and S3 error
	// codes; 0 passes the PUT through.
	script []scripted
	parts  map[string]fakeObject // in-flight multipart uploads by upload ID
}

type fakeObject struct {
	body        []byte
	contentType string
	sha256      string
}

type scripted struct {
	status int
	code   string
}

// newFake serves a fake on a test server and returns its endpoint.
func newFake(t *testing.T) (*fakeS3, string) {
	t.Helper()
	f := &fakeS3{objs: map[string]fakeObject{}, parts: map[string]fakeObject{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeS3) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	line := r.Method + " " + r.URL.Path
	if v := r.Header.Get("If-None-Match"); v != "" {
		line += " if-none-match " + v
	}
	f.reqs = append(f.reqs, line)
	if f.rejectConditional && r.Header.Get("If-None-Match") != "" {
		s3Error(w, http.StatusNotImplemented, "NotImplemented")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
		f.list(w, bucket, r.URL.Query())
		return
	}
	id := bucket + "/" + key
	q := r.URL.Query()
	switch r.Method {
	case http.MethodPost:
		if q.Has("uploads") {
			uid := fmt.Sprintf("u%d", len(f.parts)+1)
			f.parts[uid] = fakeObject{contentType: r.Header.Get("Content-Type"), sha256: r.Header.Get("X-Amz-Meta-Sha256")}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, bucket, key, uid)
			return
		}
		if uid := q.Get("uploadId"); uid != "" {
			f.objs[id] = f.parts[uid]
			delete(f.parts, uid)
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><ETag>"e"</ETag></CompleteMultipartUploadResult>`, bucket, key)
			return
		}
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	case http.MethodPut:
		if uid := q.Get("uploadId"); uid != "" && q.Has("partNumber") {
			up := f.parts[uid]
			up.body = append(up.body, body...)
			f.parts[uid] = up
			w.Header().Set("ETag", `"p"`)
			if cs := r.Header.Get("X-Amz-Checksum-Sha256"); cs != "" {
				w.Header().Set("X-Amz-Checksum-Sha256", cs)
			}
			return
		}
		if len(f.script) > 0 {
			s := f.script[0]
			f.script = f.script[1:]
			if s.status != 0 {
				s3Error(w, s.status, s.code)
				return
			}
		}
		f.objs[id] = fakeObject{body: body, contentType: r.Header.Get("Content-Type"), sha256: r.Header.Get("X-Amz-Meta-Sha256")}
		w.Header().Set("ETag", `"e"`)
	case http.MethodHead, http.MethodGet:
		o, ok := f.objs[id]
		if !ok {
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		f.serveObject(w, r, o)
	case http.MethodDelete:
		delete(f.objs, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func (f *fakeS3) serveObject(w http.ResponseWriter, r *http.Request, o fakeObject) {
	h := w.Header()
	h.Set("Content-Type", o.contentType)
	h.Set("ETag", `"e"`)
	h.Set("X-Amz-Meta-Sha256", o.sha256)
	b, status := o.body, http.StatusOK
	if rg, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
		first, last, _ := strings.Cut(rg, "-")
		lo, _ := strconv.Atoi(first)
		if lo < 0 || lo >= len(o.body) {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", len(o.body)))
			s3Error(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
			return
		}
		hi := len(o.body) - 1
		if last != "" {
			if parsed, err := strconv.Atoi(last); err == nil && parsed < hi {
				hi = parsed
			}
		}
		if hi < lo {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", len(o.body)))
			s3Error(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
			return
		}
		b, status = o.body[lo:hi+1], http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", lo, hi, len(o.body)))
	}
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method == http.MethodGet {
		_, _ = w.Write(b)
	}
}

// listPage is the most keys one ListObjectsV2 answer holds, as the service's.
const listPage = 1000

// list answers ListObjectsV2 as the service does: keys in order, at most
// listPage (or max-keys) of them, and when more follow, IsTruncated with the
// last key as the continuation token the next request sends back.
func (f *fakeS3) list(w http.ResponseWriter, bucket string, q url.Values) {
	prefix, after := q.Get("prefix"), q.Get("continuation-token")
	limit := listPage
	if n, err := strconv.Atoi(q.Get("max-keys")); err == nil && n > 0 {
		limit = min(n, listPage)
	}
	var keys []string
	for id := range f.objs {
		if k, ok := strings.CutPrefix(id, bucket+"/"); ok && strings.HasPrefix(k, prefix) && k > after {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	truncated := len(keys) > limit
	keys = keys[:min(len(keys), limit)]
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, "<Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><IsTruncated>%v</IsTruncated>", bucket, prefix, len(keys), truncated)
	if truncated {
		fmt.Fprintf(&b, "<NextContinuationToken>%s</NextContinuationToken>", keys[len(keys)-1])
	}
	for _, k := range keys {
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>%d</Size></Contents>", k, len(f.objs[bucket+"/"+k].body))
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

// fakeStore opens the provider on bucket bkt of the fake at endpoint, under
// prefix, signing at presign when it is set.
func fakeStore(t *testing.T, endpoint, prefix, presign string) *Store {
	t.Helper()
	s3server.Isolate(t)
	q := url.Values{"region": {"us-east-1"}, "endpoint": {endpoint}, "use_path_style": {"true"}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	s, err := New(t.Context(), Config{URL: "s3://bkt?" + q.Encode(), PresignEndpoint: presign})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}
