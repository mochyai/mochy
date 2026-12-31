package probe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

var emptyJSONBody = []byte("{}")

var validationJSONKeys = []string{"error", "detail", "message", "msg", "type", "code"}

var unsupportedRouteHints = []string{
	"not found",
	"not implemented",
	"unknown endpoint",
	"unknown path",
	"invalid url",
	"unsupported endpoint",
	"unsupported path",
}

// mayProbeRelayFormats gates speculative cross-protocol probes on custom
// drafts: never spray credentials across other protocol headers when the
// primary read failed with auth refusal, redirect, transport error, or 5xx.
// Allow when auth succeeded, when a keyless list succeeded, when no list ran,
// or when the initial /models path was not served (404/405).
func mayProbeRelayFormats(auth domain.ProbeAuthResult, hasList bool, list result) bool {
	if auth == domain.AuthOK {
		return true
	}
	if auth == domain.AuthInvalid {
		return false
	}
	if !hasList || list.OK {
		return true
	}
	return list.Err != nil && list.Err.Kind == domain.ProbeHTTP &&
		(list.Err.Status == http.StatusNotFound || list.Err.Status == http.StatusMethodNotAllowed)
}

// probeRelayFormats sends concurrent zero-token requests to detect which
// request protocols a custom channel accepts. All requests are unkeyed for
// auth judgment so they never override Probe's primary auth result.
func (r *Reader) probeRelayFormats(ctx context.Context, c app.ProbeChannel) ([]domain.Format, domain.Endpoints) {
	base := strings.TrimRight(c.Channel.BaseURL(), "/")
	if base == "" {
		return nil, nil
	}
	root := relayRoot(base)
	if root == "" {
		root = base
	}

	var (
		wg                        sync.WaitGroup
		hasChat, hasResp          bool
		hasAnth, hasGem           bool
		anthEndpoint, gemEndpoint domain.Endpoint
		hasAnthEp, hasGemEp       bool
	)

	wg.Go(func() {
		res := r.get(ctx, c, request{
			method: http.MethodPost,
			url:    join(base, "/chat/completions"),
			bound:  base,
			body:   emptyJSONBody,
			auth:   bearer(c.Key),
		})
		hasChat = isValidationJSON(res)
	})

	wg.Go(func() {
		res := r.get(ctx, c, request{
			method: http.MethodPost,
			url:    join(base, "/responses"),
			bound:  base,
			body:   emptyJSONBody,
			auth:   bearer(c.Key),
		})
		hasResp = isValidationJSON(res)
	})

	wg.Go(func() {
		anthBase := root
		if hasTrailingSegment(base, "/anthropic") {
			anthBase = base
		}
		hdr := map[string]string{"anthropic-version": "2023-06-01"}
		if c.Target.Location == egress.LocationBrowser {
			hdr["anthropic-dangerous-direct-browser-access"] = "true"
		}
		res := r.get(ctx, c, request{
			method: http.MethodPost,
			url:    join(anthBase, "/v1/messages"),
			bound:  anthBase,
			body:   emptyJSONBody,
			header: hdr,
			auth:   headerKey("x-api-key", c.Key),
		})
		if isValidationJSON(res) {
			hasAnth = true
			if anthBase != base {
				anthEndpoint = domain.Endpoint{Mode: domain.EndpointBase, URL: anthBase}
				hasAnthEp = true
			}
		}
	})

	wg.Go(func() {
		candidates := []string{root, join(root, "/gemini")}
		bound := root
		if hasTrailingSegment(base, "/gemini") {
			candidates = []string{base}
			bound = base
		}
		for _, gemBase := range candidates {
			res := r.get(ctx, c, request{
				url:   join(gemBase, "/v1beta/models?pageSize=20"),
				bound: bound,
				auth:  headerKey("x-goog-api-key", c.Key),
			})
			if isGeminiList(res) {
				hasGem = true
				if gemBase != base {
					gemEndpoint = domain.Endpoint{Mode: domain.EndpointBase, URL: gemBase}
					hasGemEp = true
				}
				return
			}
		}
	})

	wg.Wait()

	var formats []domain.Format
	var endpoints domain.Endpoints
	if hasChat {
		formats = append(formats, domain.FormatOpenAI)
	}
	if hasResp {
		formats = append(formats, domain.FormatOpenAIResponses)
	}
	if hasAnth {
		formats = append(formats, domain.FormatAnthropic)
		if hasAnthEp {
			if endpoints == nil {
				endpoints = make(domain.Endpoints)
			}
			endpoints[domain.FormatAnthropic] = anthEndpoint
		}
	}
	if hasGem {
		formats = append(formats, domain.FormatGoogle)
		if hasGemEp {
			if endpoints == nil {
				endpoints = make(domain.Endpoints)
			}
			endpoints[domain.FormatGoogle] = gemEndpoint
		}
	}
	return formats, endpoints
}

// isValidationJSON reports whether an empty-body POST received a structured
// 400/422 JSON validation error (not auth/region/HTML/unknown-route errors),
// proving the endpoint exists and parsed the protocol request without consuming
// tokens.
func isValidationJSON(res result) bool {
	if res.Err == nil || res.Err.Kind != domain.ProbeHTTP {
		return false
	}
	if res.Err.Status != http.StatusBadRequest && res.Err.Status != http.StatusUnprocessableEntity {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(res.body, &obj); err != nil {
		return false
	}
	matched := false
	for _, k := range validationJSONKeys {
		if _, ok := obj[k]; ok {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	lower := strings.ToLower(string(res.body))
	for _, hint := range unsupportedRouteHints {
		if strings.Contains(lower, hint) {
			return false
		}
	}
	return true
}

func isGeminiList(res result) bool {
	if !res.OK {
		return false
	}
	models, _, err := parseGemini(res.body)
	return err == nil && len(models) > 0
}

func hasTrailingSegment(raw, seg string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	_, ok := trimTrailingSegment(strings.TrimRight(u.Path, "/"), seg)
	return ok
}

// channelWithDetected builds a draft ProbeChannel carrying detected formats and
// endpoints so Reader.Probe can fetch the native model list once without a
// second round-trip from the client.
func channelWithDetected(c app.ProbeChannel, formats []domain.Format, endpoints domain.Endpoints) (app.ProbeChannel, bool) {
	if len(formats) == 0 {
		return c, false
	}
	ch, err := domain.NewChannel(c.Channel.ID(), c.Channel.Scope(), c.Channel.Name(), c.Channel.BaseURL(),
		formats[0], c.Channel.Location(), domain.NoCredential(), nil)
	if err != nil {
		return c, false
	}
	if err := ch.SetFormats(formats); err != nil {
		return c, false
	}
	if len(endpoints) > 0 {
		if err := ch.SetEndpoints(endpoints); err != nil {
			return c, false
		}
	}
	c.Channel = ch
	return c, true
}
