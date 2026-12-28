package control

import (
	"net/http"

	"github.com/mochyai/mochy/internal/model/domain"
)

// userAgent names the app on every request model sends a channel, whatever
// row or SDK builds it: not an SDK's or the HTTP library's default, which
// claim another client or tell the upstream nothing.
const userAgent = "Mochy"

// ChannelHeader is the headers every request model sends the channel at
// baseURL carries, its chat calls and its probes alike: the User-Agent,
// then a known channel's own headers with this deployment's site address.
// egress is not told of them: they are request content.
func ChannelHeader(baseURL, site string) http.Header {
	h := http.Header{"User-Agent": {userAgent}}
	if p, ok := domain.MatchPreset(baseURL); ok {
		for k, v := range p.RequestHeaders(site) {
			h.Set(k, v)
		}
	}
	return h
}

// WithHeader sets h on every request rt sends, over what the request
// already carries.
func WithHeader(rt http.RoundTripper, h http.Header) http.RoundTripper {
	return headerTransport{next: rt, h: h}
}

type headerTransport struct {
	next http.RoundTripper
	h    http.Header
}

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if r.Header == nil {
		r.Header = http.Header{}
	}
	for k, v := range t.h {
		r.Header[k] = append([]string(nil), v...)
	}
	return t.next.RoundTrip(r)
}
