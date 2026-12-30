package domain

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// MaxPreviewPorts bounds the number of dedicated preview ports a single server
// may open via --preview-listen=host:start-end.
const MaxPreviewPorts = 64

type previewPolicy struct {
	origin              PreviewOriginKind
	domain              string
	allowSameSiteDomain bool
	listen              string
	listenAddrs         []string
	ports               []uint16
	listenPort          uint16
	siteURLs            []string
	mode                string
}

func planPreviewPolicy(cfg RawConfig, scope ListenScope) (previewPolicy, error) {
	dom := strings.TrimSpace(cfg.PreviewDomain)
	addr := strings.TrimSpace(cfg.PreviewListen)
	if cfg.Form == FormDesktop && (dom != "" || addr != "") {
		return previewPolicy{}, fmt.Errorf("%w: desktop form uses loopback previews only", ErrAxisProviderNotAllowed)
	}
	if addr != "" && cfg.Form != FormSingle {
		return previewPolicy{}, fmt.Errorf("%w: %s does not allow dedicated preview listener %q", ErrAxisProviderNotAllowed, cfg.Form, addr)
	}
	if dom != "" && addr != "" {
		return previewPolicy{}, fmt.Errorf("%w: preview domain and preview listen are mutually exclusive", ErrInvalidConfig)
	}

	var (
		listenAddrs []string
		ports       []uint16
	)
	if addr != "" {
		host, parsedPorts, parsedAddrs, err := parsePreviewListen(addr)
		if err != nil {
			return previewPolicy{}, err
		}
		if scope != ListenAny && !isLoopbackHost(host) {
			return previewPolicy{}, fmt.Errorf("%w: preview listen %q is not loopback", ErrAxisProviderNotAllowed, addr)
		}
		listenPort := optionalPort(cfg.Listen)
		metricsPort := optionalPort(cfg.MetricsAddr)
		for _, p := range parsedPorts {
			if (listenPort != 0 && p == listenPort) || (metricsPort != 0 && p == metricsPort) {
				return previewPolicy{}, fmt.Errorf("%w: preview listen %q overlaps listen or metrics port %d", ErrInvalidConfig, addr, p)
			}
		}
		ports = parsedPorts
		listenAddrs = parsedAddrs
	}

	var siteURLs []string
	if s := strings.TrimSpace(cfg.SiteURL); s != "" {
		siteURLs = append(siteURLs, s)
	}
	if b := strings.TrimSpace(cfg.BaseURL); b != "" {
		siteURLs = append(siteURLs, b)
	}

	origin := PreviewOriginDisabled
	switch {
	case dom != "":
		origin = PreviewOriginDomain
	case addr != "":
		origin = PreviewOriginDedicatedPort
	case cfg.Form == FormDesktop:
		origin = PreviewOriginLoopback
	case cfg.Form == FormSingle && isLoopbackListen(cfg.Listen) &&
		isEmptyOrLoopbackURL(cfg.SiteURL) && isEmptyOrLoopbackURL(cfg.BaseURL):
		origin = PreviewOriginLoopback
	}

	mode := PreviewModeDisabled
	if origin != PreviewOriginDisabled {
		mode = PreviewModeIsolatedProxy
	}

	return previewPolicy{
		origin:              origin,
		domain:              dom,
		allowSameSiteDomain: cfg.Form == FormSingle && origin == PreviewOriginDomain,
		listen:              addr,
		listenAddrs:         listenAddrs,
		ports:               ports,
		listenPort:          optionalPort(cfg.Listen),
		siteURLs:            siteURLs,
		mode:                mode,
	}, nil
}

func parsePreviewListen(raw string) (string, []uint16, []string, error) {
	host, portSpec, err := net.SplitHostPort(raw)
	if err != nil {
		return "", nil, nil, fmt.Errorf("%w: preview listen %q: %v", ErrInvalidConfig, raw, err)
	}
	if portSpec == "" {
		return "", nil, nil, fmt.Errorf("%w: preview listen %q: missing port", ErrInvalidConfig, raw)
	}
	if startStr, endStr, isRange := strings.Cut(portSpec, "-"); isRange {
		start, err := strconv.ParseUint(startStr, 10, 16)
		if err != nil || start == 0 {
			return "", nil, nil, fmt.Errorf("%w: preview listen %q: invalid range start %q", ErrInvalidConfig, raw, startStr)
		}
		end, err := strconv.ParseUint(endStr, 10, 16)
		if err != nil || end == 0 || end < start {
			return "", nil, nil, fmt.Errorf("%w: preview listen %q: invalid range end %q", ErrInvalidConfig, raw, endStr)
		}
		count := int(end) - int(start) + 1
		if count > MaxPreviewPorts {
			return "", nil, nil, fmt.Errorf("%w: preview listen %q exceeds max %d ports", ErrInvalidConfig, raw, MaxPreviewPorts)
		}
		ports := make([]uint16, 0, count)
		addrs := make([]string, 0, count)
		for p := int(start); p <= int(end); p++ {
			ports = append(ports, uint16(p))
			addrs = append(addrs, net.JoinHostPort(host, strconv.Itoa(p)))
		}
		return host, ports, addrs, nil
	}
	p, err := strconv.ParseUint(portSpec, 10, 16)
	if err != nil {
		return "", nil, nil, fmt.Errorf("%w: preview listen %q: invalid port %q", ErrInvalidConfig, raw, portSpec)
	}
	addrs := []string{net.JoinHostPort(host, strconv.FormatUint(p, 10))}
	var ports []uint16
	if p > 0 {
		ports = []uint16{uint16(p)}
	}
	return host, ports, addrs, nil
}

func optionalPort(addr string) uint16 {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	p, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(p)
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	return err == nil && isLoopbackHost(host)
}

func isEmptyOrLoopbackURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	s := raw
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host != "" && isLoopbackHost(host)
}
