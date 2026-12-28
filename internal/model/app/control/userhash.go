package control

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/mochyai/mochy/internal/kernel"
)

// userHash is the stable hash of owner a deployment channel sends upstream
// in its UserIDField, for providers that tell abuse apart per end user:
// HMAC-SHA256 under the deployment's key, 32 hex digits (old
// channelTerms.transport). It cannot be turned back into the owner.
func userHash(key []byte, owner kernel.OwnerID) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(owner))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// withUserField sets field to id in every JSON body rt posts; rt itself
// when field is "".
func withUserField(rt http.RoundTripper, field, id string) http.RoundTripper {
	if field == "" {
		return rt
	}
	return userFieldTransport{next: rt, field: field, id: id}
}

type userFieldTransport struct {
	next      http.RoundTripper
	field, id string
}

func (t userFieldTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil || req.Method != http.MethodPost {
		return t.next.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	if cerr := req.Body.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	body = withLeadingField(body, t.field, t.id)
	req = req.Clone(req.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	return t.next.RoundTrip(req)
}

// withLeadingField puts field: value first in a JSON object body, so the
// rest of the body, and the provider's prompt cache with it, is unchanged
// byte for byte; a body that is not an object is left alone.
func withLeadingField(body []byte, field, value string) []byte {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return body
	}
	name, _ := json.Marshal(field) // a string always marshals
	val, _ := json.Marshal(value)  // a string always marshals
	out := make([]byte, 0, len(trimmed)+len(name)+len(val)+2)
	out = append(out, '{')
	out = append(out, name...)
	out = append(out, ':')
	out = append(out, val...)
	if rest := bytes.TrimLeft(trimmed[1:], " \t\r\n"); len(rest) > 0 && rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, trimmed[1:]...)
}
