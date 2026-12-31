package domain

import (
	"fmt"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
)

// Guard bounds the requests a user's browser or computer sends for the
// platform: a request stays within its channel's base URL, so the sender
// cannot be turned into a general proxy. Every sender other than the
// server applies it.
type Guard struct {
	// AnyHTTP allows plain http to any host. Without it plain http is only
	// allowed to loopback: a browser page must not reach the LAN
	// unencrypted, while a computer reaching its own LAN model server is
	// the point.
	AnyHTTP          bool
	BrowserForbidden bool
	MaxRequestBytes  int64
	MaxHeaderBytes   int
}

// ParseBound parses a channel's base URL, or the part of its full endpoint
// up to the model, as the bound of its requests.
func (g Guard) ParseBound(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, invalid("bound does not parse")
	}
	if err := g.checkURL(u); err != nil {
		return nil, err
	}
	if u.RawQuery != "" {
		return nil, invalid("bound must not contain a query")
	}
	return u, nil
}

// Check refuses r unless it stays within r.Bound and the guard's limits.
// The headers checked are the ones sent: r.Header with r.Auth applied.
func (g Guard) Check(r Request) error {
	bound, err := g.ParseBound(r.Bound)
	if err != nil {
		return err
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return invalid("url does not parse")
	}
	if err := g.checkURL(u); err != nil {
		return err
	}
	if err := within(u, bound); err != nil {
		return err
	}
	if r.Method == "" || !validMethod(r.Method) {
		return invalid("method is not a token")
	}
	if r.Method == http.MethodConnect || r.Method == http.MethodTrace {
		return invalid("method " + r.Method + " is not allowed")
	}
	if int64(len(r.Body)) > g.MaxRequestBytes {
		return invalid("request body exceeds limit")
	}
	h := r.Header.Clone()
	if h == nil {
		h = http.Header{}
	}
	r.Auth.Apply(h)
	if g.BrowserForbidden {
		if err := CheckBrowserHeader(h); err != nil {
			return err
		}
	}
	return CheckHeader(h, g.MaxHeaderBytes)
}

func (g Guard) checkURL(u *url.URL) error {
	if !u.IsAbs() || u.Host == "" {
		return invalid("an absolute URL is required")
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return invalid("URL scheme must be http or https")
	}
	if strings.EqualFold(u.Scheme, "http") && !g.AnyHTTP && !loopback(u.Hostname()) {
		return Refuse(ReasonMixedContent, "https is required for a non-loopback URL")
	}
	if u.User != nil || u.Fragment != "" {
		return invalid("URL must not contain userinfo or fragment")
	}
	return nil
}

func loopback(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

// within: scheme and host, port included, compare case-insensitively; the
// path compares by segment, so /v10 is not under /v1. The receiving server
// resolves dot segments, so "/v1/../admin" would leave a /v1 bound; they
// are checked decoded, which also catches "%2e%2e". A host that names no
// port stays on the scheme's default one.
func within(u, bound *url.URL) error {
	if !strings.EqualFold(u.Scheme, bound.Scheme) || !strings.EqualFold(u.Host, bound.Host) {
		return invalid("request URL is outside its bound")
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return invalid("request path must not contain dot segments")
		}
	}
	base := strings.TrimSuffix(bound.EscapedPath(), "/")
	p := u.EscapedPath()
	if base != "" && p != base && !strings.HasPrefix(p, base+"/") {
		return invalid("request path is outside its bound")
	}
	return nil
}

func validMethod(m string) bool {
	for _, r := range m {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune(`()<>@,;:\"/[]?={}`, r) {
			return false
		}
	}
	return true
}

// browserForbiddenHeaders lists exact WHATWG Fetch forbidden request header
// names in lower-case; requests sent from a browser cannot set them and are
// refused before hop-by-hop skipping.
var browserForbiddenHeaders = map[string]bool{
	"accept-charset":                 true,
	"accept-encoding":                true,
	"access-control-request-headers": true,
	"access-control-request-method":  true,
	"connection":                     true,
	"content-length":                 true,
	"cookie":                         true,
	"cookie2":                        true,
	"date":                           true,
	"dnt":                            true,
	"expect":                         true,
	"host":                           true,
	"keep-alive":                     true,
	"origin":                         true,
	"permissions-policy":             true,
	"referer":                        true,
	"set-cookie":                     true,
	"te":                             true,
	"trailer":                        true,
	"transfer-encoding":              true,
	"upgrade":                        true,
	"via":                            true,
}

// CheckBrowserHeader refuses WHATWG Fetch forbidden request headers (exact
// names, Proxy-/Sec- prefixes, and method-override headers targeting CONNECT,
// TRACE, or TRACK, matched case-insensitively).
func CheckBrowserHeader(h http.Header) error {
	for k, vals := range h {
		lower := strings.ToLower(k)
		if browserForbiddenHeaders[lower] || strings.HasPrefix(lower, "proxy-") || strings.HasPrefix(lower, "sec-") ||
			(isMethodOverrideHeader(lower) && hasForbiddenMethodOverride(vals)) {
			return Refuse(ReasonForbiddenHeader, textproto.CanonicalMIMEHeaderKey(k))
		}
	}
	return nil
}

func isMethodOverrideHeader(lower string) bool {
	return lower == "x-http-method" || lower == "x-http-method-override" || lower == "x-method-override"
}

func hasForbiddenMethodOverride(vals []string) bool {
	for _, raw := range vals {
		for part := range strings.SplitSeq(raw, ",") {
			switch strings.ToUpper(strings.Trim(part, " \t")) {
			case "CONNECT", "TRACE", "TRACK":
				return true
			}
		}
	}
	return false
}

// hopHeaders belong to one connection, not to the request or response, so
// they are never forwarded; the sending side sets its own.
var hopHeaders = map[string]bool{
	"Host": true, "Content-Length": true,
	"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true,
	"Proxy-Authorization": true, "Proxy-Connection": true, "Te": true,
	"Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// CleanHeader copies h without hop-by-hop headers.
func CleanHeader(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, v := range h {
		if !hopHeaders[http.CanonicalHeaderKey(k)] {
			out[k] = append([]string(nil), v...)
		}
	}
	return out
}

// CheckHeader refuses a header name or value carrying CR or LF and
// headers over maxBytes in total; hop-by-hop headers do not count, since
// they are never forwarded.
func CheckHeader(h http.Header, maxBytes int) error {
	total := 0
	for k, vs := range h {
		name := textproto.CanonicalMIMEHeaderKey(k)
		if name == "" || strings.ContainsAny(k, "\r\n") {
			return Refuse(ReasonForbiddenHeader, "header name is invalid")
		}
		if hopHeaders[name] {
			continue
		}
		total += len(name)
		for _, v := range vs {
			if strings.ContainsAny(v, "\r\n") {
				return Refuse(ReasonForbiddenHeader, fmt.Sprintf("header %s contains a newline", name))
			}
			total += len(v)
		}
		if total > maxBytes {
			return invalid("headers exceed limit")
		}
	}
	return nil
}

func invalid(detail string) *Error { return Refuse(ReasonInvalidRequest, detail) }
