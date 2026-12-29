// Package probe reads channels' model lists, keys and balances for
// model/app.Probe (main #161): one GET per thing read, each upstream's
// answer parsed into fixed fields. Every request leaves through the
// egress.Sender from the channel's target; nothing of an answer beyond
// those fields, and nothing of a key, leaves the package.
package probe

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// maxBody bounds an upstream's answer.
const maxBody = 16 << 20

// result is one request's outcome; body stays package-private and is never
// returned outside probe.
type result struct {
	domain.ProbeOutcome
	body   []byte
	header http.Header
}

func failed(keyed bool, kind domain.ProbeKind, status int) result {
	return result{ProbeOutcome: domain.ProbeOutcome{Keyed: keyed, Err: &domain.ProbeError{Kind: kind, Status: status}}}
}

// request is one HTTP call to a channel. auth carries the key, when the read
// sends one; public marks a read that is the same for everyone and
// carries none of the channel's headers.
type request struct {
	// url is sent within bound, the base it was joined to.
	url, bound string
	method     string
	body       []byte
	header     map[string]string
	auth       egress.Auth
	keyed      bool
	public     bool
}

// get sends r through the sender from c's target. A request is keyed (its
// answer judges the key) only when it was meant to and c has a key.
func (rd *Reader) get(ctx context.Context, c app.ProbeChannel, r request) result {
	keyed := r.keyed && c.Key.Reveal() != ""
	method := r.method
	if method == "" {
		method = http.MethodGet
	}
	h := http.Header{"Accept": {"application/json"}}
	if len(r.body) > 0 {
		h.Set("Content-Type", "application/json")
	}
	if !r.public {
		for k, v := range c.Header {
			h[k] = append([]string(nil), v...)
		}
	}
	for k, v := range r.header {
		h.Set(k, v)
	}
	t := c.Target
	if r.public {
		t = egress.Target{Location: egress.LocationServer}
	}
	resp, err := rd.sender.Send(ctx, t, egress.Request{ID: kernel.RequestID("probe_" + rand.Text()), Method: method,
		URL: r.url, Bound: r.bound, Header: h, Body: r.body, Auth: r.auth, Attempt: egress.Attempt{ChannelID: string(c.Channel.ID())}})
	if err != nil {
		return failed(keyed, domain.ProbeNetwork, 0)
	}
	body, over, err := read(resp)
	switch {
	case over:
		return failed(keyed, domain.ProbeHTTP, resp.Status)
	case err != nil:
		return failed(keyed, domain.ProbeNetwork, 0)
	case resp.Status >= 200 && resp.Status < 300:
		return result{ProbeOutcome: domain.ProbeOutcome{Keyed: keyed, OK: true}, body: body, header: resp.Header}
	}
	return result{ProbeOutcome: domain.ProbeOutcome{Keyed: keyed, Err: domain.ClassifyProbe(resp.Status, body)}, body: body, header: resp.Header}
}

// read is resp's body up to maxBody; over when it is longer.
func read(resp *egress.Response) (body []byte, over bool, err error) {
	for chunk, err := range resp.Body {
		if err != nil {
			return nil, false, err
		}
		if len(body)+len(chunk) > maxBody {
			return nil, true, nil
		}
		body = append(body, chunk...)
	}
	return body, false, nil
}

func bearer(key kernel.Secret) egress.Auth {
	if key.Reveal() == "" {
		return egress.Auth{}
	}
	return egress.Auth{Header: "Authorization", Prefix: "Bearer ", Value: key}
}

func headerKey(name string, key kernel.Secret) egress.Auth {
	if key.Reveal() == "" {
		return egress.Auth{}
	}
	return egress.Auth{Header: name, Value: key}
}

// join appends path to base, one slash between them.
func join(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}
