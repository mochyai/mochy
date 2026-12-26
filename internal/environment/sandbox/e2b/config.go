// Package e2b implements the execenv sandbox provider backed by E2B
// Firecracker microVMs over pure Go net/http (Control Plane REST + envd
// Connect-RPC). It imports only Go stdlib and L0 internal packages.
package e2b

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

const (
	// ProviderID is Ref.Provider for every E2B sandbox world.
	ProviderID = "e2b"

	DefaultDomain          = "e2b.app"
	DefaultTemplate        = "base"
	DefaultTimeoutSeconds  = 1800
	DefaultTaskTimeout     = 60 * time.Second
	DefaultMaxOutputBytes  = 16 << 20
	DefaultIsolationTTL    = 15 * time.Minute
	DefaultLabelPrefix     = "mochy"
	DefaultDenyOut         = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,169.254.0.0/16,127.0.0.0/8,::1/128,fc00::/7,fe80::/10,ff00::/8,64:ff9b::/96,64:ff9b:1::/48,2002::/16,2001::/32"
	DefaultProfileCPU      = 2
	DefaultProfileMemoryMB = 2048
	HeavyProfileCPU        = 4
	HeavyProfileMemoryMB   = 4096

	ProfileDefault = "default"
	ProfileHeavy   = "heavy"
)

var mandatoryDenyPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
}

// Config configures the E2B provider. All fields stay comparable so server
// configuration equality checks work cleanly.
type Config struct {
	Provider               string
	LabelPrefix            string
	APIKey                 kernel.Secret
	Domain                 string
	APIURL                 string
	SandboxURL             string
	Template               string
	HeavyTemplate          string
	Resizable              bool
	TimeoutSeconds         int
	PausedRetentionSeconds int64
	DenyOut                string
	AllowOut               string
	DNS                    string
	AllowPublicTraffic     bool
	AllowInternetAccess    *bool // nil defaults to true unless spec.NetworkMode == "none"
	User                   string
	HelperDir              string
	TaskTimeout            time.Duration
	MaxOutputBytes         int
	IsolationCheckTTL      time.Duration
	LegacyAPI              bool
	HTTPClient             *http.Client
	Clock                  kernel.Clock
}

// Defaults holds the E2B provider's default settings.
var Defaults = Config{
	Provider:          ProviderID,
	LabelPrefix:       DefaultLabelPrefix,
	Domain:            DefaultDomain,
	Template:          DefaultTemplate,
	TimeoutSeconds:    DefaultTimeoutSeconds,
	DenyOut:           DefaultDenyOut,
	TaskTimeout:       DefaultTaskTimeout,
	MaxOutputBytes:    DefaultMaxOutputBytes,
	IsolationCheckTTL: DefaultIsolationTTL,
}

func (c Config) withDefaults() Config {
	pick := func(v, def string) string {
		if strings.TrimSpace(v) == "" {
			return def
		}
		return strings.TrimSpace(v)
	}
	c.Provider = pick(c.Provider, Defaults.Provider)
	c.LabelPrefix = pick(c.LabelPrefix, Defaults.LabelPrefix)
	c.Domain = pick(c.Domain, Defaults.Domain)
	c.Template = pick(c.Template, Defaults.Template)
	c.DenyOut = pick(c.DenyOut, Defaults.DenyOut)
	if c.TimeoutSeconds <= 0 {
		c.TimeoutSeconds = Defaults.TimeoutSeconds
	}
	if c.TaskTimeout <= 0 {
		c.TaskTimeout = Defaults.TaskTimeout
	}
	if c.MaxOutputBytes <= 0 {
		c.MaxOutputBytes = Defaults.MaxOutputBytes
	}
	if c.IsolationCheckTTL <= 0 {
		c.IsolationCheckTTL = Defaults.IsolationCheckTTL
	}
	return c
}

// Validate checks configuration invariants before constructing Provider.
func (c Config) Validate() error {
	if strings.TrimSpace(c.APIKey.Reveal()) == "" {
		return fmt.Errorf("e2b: api key is required (set E2B_API_KEY or e2b.api_key)")
	}
	if c.TimeoutSeconds < 0 {
		return fmt.Errorf("e2b: timeout %d cannot be negative", c.TimeoutSeconds)
	}
	if c.APIURL != "" {
		u, err := url.Parse(c.APIURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("e2b: invalid api_url %q", c.APIURL)
		}
	}
	if c.SandboxURL != "" {
		u, err := url.Parse(c.SandboxURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("e2b: invalid sandbox_url %q", c.SandboxURL)
		}
	}
	for _, cidr := range parseCSV(c.DenyOut) {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return fmt.Errorf("e2b: invalid network_deny_out CIDR %q: %w", cidr, err)
		}
	}
	for _, cidr := range parseCSV(c.AllowOut) {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return fmt.Errorf("e2b: invalid network_allow_out CIDR %q: %w", cidr, err)
		}
	}
	return nil
}

func (c Config) apiBaseURL() string {
	if c.APIURL != "" {
		return strings.TrimRight(c.APIURL, "/")
	}
	return "https://api." + strings.TrimPrefix(strings.TrimRight(c.Domain, "/"), "https://")
}

func (c Config) envdBaseURL(sandboxID, sandboxDomain string) string {
	if c.SandboxURL != "" {
		return strings.TrimRight(c.SandboxURL, "/")
	}
	dom := strings.TrimSpace(sandboxDomain)
	if dom == "" {
		dom = c.Domain
	}
	return fmt.Sprintf("https://49983-%s.%s", sandboxID, dom)
}

func (c Config) internetAllowed() bool {
	if c.AllowInternetAccess == nil {
		return true
	}
	return *c.AllowInternetAccess
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// denyOutCoversMandatory reports whether denyOutCSV blocks all mandatory
// RFC1918, CGNAT, link-local/metadata, and loopback ranges.
func denyOutCoversMandatory(denyOutCSV string) bool {
	var parsed []netip.Prefix
	for _, raw := range parseCSV(denyOutCSV) {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			return false
		}
		parsed = append(parsed, p.Masked())
	}
	for _, want := range mandatoryDenyPrefixes {
		covered := false
		for _, p := range parsed {
			if p.Bits() <= want.Bits() && p.Contains(want.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// allowOutOverlapsBlocked reports whether any prefix in allowOutCSV overlaps
// any mandatory private/CGNAT/metadata/loopback range or any prefix in
// denyOutCSV. In E2B, allowOut takes precedence over denyOut, so an overlap
// would punch a hole through egress isolation.
func allowOutOverlapsBlocked(allowOutCSV, denyOutCSV string) (string, bool) {
	allowRaw := parseCSV(allowOutCSV)
	if len(allowRaw) == 0 {
		return "", false
	}
	blocked := make([]netip.Prefix, 0, len(mandatoryDenyPrefixes))
	blocked = append(blocked, mandatoryDenyPrefixes...)
	for _, raw := range parseCSV(denyOutCSV) {
		if p, err := netip.ParsePrefix(raw); err == nil {
			blocked = append(blocked, p.Masked())
		}
	}
	for _, raw := range allowRaw {
		a, err := netip.ParsePrefix(raw)
		if err != nil {
			return fmt.Sprintf("invalid allowOut CIDR %q", raw), true
		}
		a = a.Masked()
		for _, b := range blocked {
			if a.Overlaps(b) {
				return fmt.Sprintf("%s overlaps blocked range %s", a, b), true
			}
		}
	}
	return "", false
}
