package localfs

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mochyai/mochy/internal/blob"
)

// shaHeader carries a signed PUT's declared SHA-256 in hex.
const shaHeader = "X-Blob-Sha256"

// SignedURL signs a URL served by Handler. A GET binds the key, expiry and
// download name; a PUT also binds Content-Type, Content-Length, the SHA-256
// header and If-None-Match: *, so any change to them fails the signature.
func (s *Store) SignedURL(_ context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	if err := blob.ValidKey(key); err != nil {
		return blob.Signed{}, err
	}
	if o.Unmeasured && !blob.IsStagingKey(key) {
		return blob.Signed{}, fmt.Errorf("blob: unmeasured upload needs a staging key")
	}
	if err := blob.CheckSignOpts(o); err != nil {
		return blob.Signed{}, err
	}
	// Unix seconds round down, so ExpiresAt never exceeds the requested TTL.
	exp := strconv.FormatInt(time.Now().Add(o.TTL).Unix(), 10)
	q := url.Values{"exp": {exp}}
	sg := blob.Signed{Method: o.Method, Headers: http.Header{}}
	if o.Method == http.MethodPut {
		if _, err := encodeHeader(blob.PutOpts{ContentType: o.ContentType}); err != nil {
			return blob.Signed{}, err
		}
		sha := hex.EncodeToString(o.SHA256[:])
		sg.Headers.Set("Content-Type", o.ContentType)
		sg.Headers.Set("If-None-Match", "*")
		sg.Headers.Set(shaHeader, sha)
		if o.Unmeasured {
			q.Set("unmeasured", "true")
			sg.Headers.Del(shaHeader)
			sg.Headers.Del("If-None-Match")
			q.Set("sig", s.mac(o.Method, key, exp, o.ContentType, "unmeasured"))
		} else {
			q.Set("sig", s.mac(o.Method, key, exp, o.ContentType, strconv.FormatInt(o.Size, 10), sha, "*"))
		}
	} else {
		q.Set("fn", o.Filename)
		if o.Attachment {
			q.Set("dl", "1")
			q.Set("sig", s.mac(o.Method, key, exp, o.Filename, "1"))
		} else {
			q.Set("sig", s.mac(o.Method, key, exp, o.Filename))
		}
	}
	sec, _ := strconv.ParseInt(exp, 10, 64) // exp came from FormatInt above
	sg.ExpiresAt = time.Unix(sec, 0)
	sg.URL = s.baseURL + "/" + url.PathEscape(key) + "?" + q.Encode()
	return sg, nil
}

// mac signs parts with each one length-prefixed, so no two different part
// lists share an encoding.
func (s *Store) mac(parts ...string) string {
	h := hmac.New(sha256.New, s.secret)
	for _, p := range parts {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(p))))
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}
