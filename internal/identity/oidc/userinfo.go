package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/mochyai/mochy/internal/identity"
)

// maxPictureBytes bounds the avatar read at login; a larger one is left
// out, as the profile's avatar policy would refuse it anyway.
const maxPictureBytes = 5 << 20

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
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, fmt.Errorf("picture %q is not an http(s) URL", raw)
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	hc := p.pictureHTTP
	if hc == nil {
		hc = p.http
	}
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
