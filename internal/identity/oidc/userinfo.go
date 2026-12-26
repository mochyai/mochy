package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/netguard"
)

// maxPictureBytes bounds the avatar read at login; a larger one is left
// out, as the profile's avatar policy would refuse it anyway.
const maxPictureBytes = 5 << 20

const maxPictureRedirects = 5

// external is the login's identity: the subject of the verified ID token
// and the profile of userinfo, read once, or of the ID token when userinfo
// fails or names another subject (OIDC Core 5.3.2). The picture, when
// there is one, is fetched once so the deployment can keep it as a file.
func (p *Provider) external(ctx context.Context, md *metadata, c claims, access string) identity.External {
	prof := c.profile
	if full, err := p.fetchUserInfo(ctx, md, access); err != nil {
		p.log.WarnContext(ctx, "oidc: userinfo failed, using the ID token's claims", "err", err)
	} else if full.Sub == c.Sub {
		prof = full
	}
	ext := identity.External{Issuer: p.cfg.Issuer, Subject: c.Sub,
		Profile: identity.ProfileClaims{DisplayName: prof.displayName(), Email: prof.Email, EmailVerified: prof.EmailVerified}}
	if prof.Picture != "" {
		pic, err := p.fetchPicture(ctx, prof.Picture)
		if err != nil {
			p.log.WarnContext(ctx, "oidc: read the profile picture", "err", err)
		}
		ext.Profile.Picture = pic
	}
	return ext
}

// fetchUserInfo calls the IdP's userinfo endpoint; Zitadel leaves the
// profile out of the ID token by default.
func (p *Provider) fetchUserInfo(ctx context.Context, md *metadata, access string) (profile, error) {
	if access == "" {
		return profile{}, errors.New("no access token")
	}
	if md.UserInfoURL == "" {
		return profile{}, errors.New("the issuer has no userinfo endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, md.UserInfoURL, nil)
	if err != nil {
		return profile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := p.http.Do(req)
	if err != nil {
		return profile{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return profile{}, fmt.Errorf("userinfo: %s", resp.Status)
	}
	var out profile
	return out, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
}

// fetchPicture reads the profile picture URL. Its type is sniffed from the
// bytes, never taken from the response, so only a real image can become
// the avatar; nil with no error when there is nothing to keep.
func (p *Provider) fetchPicture(ctx context.Context, raw string) (*identity.Picture, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("picture %q is not an http(s) URL", raw)
	}
	if addr, err := netip.ParseAddr(u.Hostname()); err == nil {
		if cerr := (netguard.Policy{AllowPrivate: true, AllowLoopback: true}).CheckAddr(addr); cerr != nil {
			return nil, fmt.Errorf("picture: %w", cerr)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	hc, cleanup := p.pictureClient()
	defer cleanup()
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("picture: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPictureBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxPictureBytes {
		return nil, fmt.Errorf("picture of %d bytes", len(data))
	}
	return &identity.Picture{ContentType: http.DetectContentType(data), Data: data}, nil
}

func checkPictureRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxPictureRedirects {
		return errors.New("picture: too many redirects")
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("picture: redirect to non-http(s) scheme %q", req.URL.Scheme)
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	return nil
}

// pictureClient wraps picture fetches with netguard so third-party or
// redirected avatar URLs cannot reach loopback, private, link-local, or cloud
// metadata endpoints. Avatars hosted directly on the configured IdP's own
// host:port remain reachable on private/loopback deployments while still
// refusing link-local and cloud metadata addresses.
func (p *Provider) pictureClient() (*http.Client, func()) {
	if p.http != nil && p.http.Transport != nil {
		if _, isStd := p.http.Transport.(*http.Transport); !isStd {
			return &http.Client{
				Transport:     p.http.Transport,
				Timeout:       p.http.Timeout,
				CheckRedirect: checkPictureRedirect,
			}, func() {}
		}
	}
	var tr *http.Transport
	if p.http != nil {
		if base, ok := p.http.Transport.(*http.Transport); ok {
			tr = base.Clone()
		}
	}
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	issuerAddr := urlHostPort(p.cfg.Issuer)
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		policy := netguard.Policy{}
		if issuerAddr != "" && strings.EqualFold(addr, issuerAddr) {
			policy = netguard.Policy{AllowPrivate: true, AllowLoopback: true}
		}
		return netguard.Dialer(policy, nil)(ctx, network, addr)
	}
	hc := &http.Client{
		Transport:     tr,
		CheckRedirect: checkPictureRedirect,
	}
	return hc, tr.CloseIdleConnections
}

func urlHostPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Port() != "" {
		return net.JoinHostPort(u.Hostname(), u.Port())
	}
	switch u.Scheme {
	case "https":
		return net.JoinHostPort(u.Hostname(), "443")
	case "http":
		return net.JoinHostPort(u.Hostname(), "80")
	default:
		return ""
	}
}
