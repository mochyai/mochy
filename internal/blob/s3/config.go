package s3

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// location is a parsed blob URL: s3://<bucket>?<params>.
type location struct {
	bucket, region, endpoint, prefix, profile string
	pathStyle                                 bool
}

// parseURL reads the old storage.blob_url form. It takes the parameters of
// gocloud's s3 opener that the old deployments set: region, endpoint,
// profile, prefix, use_path_style (or s3ForcePathStyle) and
// hostname_immutable, which is what the SDK does with a BaseEndpoint
// anyway. Any other parameter is refused, as gocloud refused an unknown
// one, so the store never runs on part of its configuration.
func parseURL(raw string) (location, error) {
	u, err := url.Parse(raw)
	if err != nil {
		// The URL may hold credentials, so the error does not quote it.
		return location{}, fmt.Errorf("s3: parse blob URL: %v", redact(err))
	}
	switch {
	case u.Scheme != "s3":
		return location{}, fmt.Errorf("s3: blob URL scheme %q, want s3", u.Scheme)
	case u.User != nil:
		return location{}, fmt.Errorf("s3: blob URL holds credentials; use the AWS credential chain")
	case u.Host == "":
		return location{}, fmt.Errorf("s3: blob URL names no bucket")
	case u.Path != "" && u.Path != "/":
		return location{}, fmt.Errorf("s3: blob URL has path %q; the key prefix is prefix=", u.Path)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return location{}, fmt.Errorf("s3: parse blob URL query: %v", redact(err))
	}
	loc := location{bucket: u.Host}
	for k, vs := range q {
		if len(vs) != 1 {
			return location{}, fmt.Errorf("s3: blob URL parameter %q given %d times", k, len(vs))
		}
		v := vs[0]
		switch k {
		case "region":
			loc.region = v
		case "endpoint":
			if err := checkEndpoint("endpoint", v); err != nil {
				return location{}, err
			}
			loc.endpoint = v
		case "profile":
			loc.profile = v
		case "prefix":
			loc.prefix = v
		case "use_path_style", "s3ForcePathStyle":
			if loc.pathStyle, err = strconv.ParseBool(v); err != nil {
				return location{}, fmt.Errorf("s3: blob URL %s=%q: want true or false", k, v)
			}
		case "hostname_immutable":
			if _, err := strconv.ParseBool(v); err != nil {
				return location{}, fmt.Errorf("s3: blob URL hostname_immutable=%q: want true or false", v)
			}
		default:
			return location{}, fmt.Errorf("s3: blob URL parameter %q is not supported", k)
		}
	}
	return loc, nil
}

// checkEndpoint requires an absolute http(s) URL with a host, no credentials
// and no query or fragment, the form the SDK takes as BaseEndpoint. The error
// names the rule the value broke and none of the value: it may carry a
// credential, and no part of a malformed one is safe to repeat (the parser
// can file userinfo under the scheme, the host or the port).
func checkEndpoint(what, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return fmt.Errorf("s3: %s is not a valid URL; want an http(s) URL such as https://s3.example.com", what)
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("s3: %s has no http or https scheme; want an http(s) URL such as https://s3.example.com", what)
	case u.Host == "":
		return fmt.Errorf("s3: %s names no host; want an http(s) URL such as https://s3.example.com", what)
	case u.User != nil:
		return fmt.Errorf("s3: %s holds credentials; use the AWS credential chain", what)
	case u.RawQuery != "" || u.Fragment != "":
		return fmt.Errorf("s3: %s has a query or fragment; want an http(s) URL such as https://s3.example.com", what)
	}
	return nil
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// parsePublicOrigin accepts only a bare HTTPS origin, optionally ending in /.
// Even empty query and fragment delimiters would change the signed URL.
func parsePublicOrigin(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", fmt.Errorf("s3: presign public origin must be an HTTPS origin without credentials, path, query or fragment")
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", fmt.Errorf("s3: presign public origin has an invalid IPv6 address")
		}
	} else {
		for label := range strings.SplitSeq(strings.TrimSuffix(host, "."), ".") {
			if !hostLabel.MatchString(label) {
				return "", fmt.Errorf("s3: presign public origin needs a valid host")
			}
		}
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
			return "", fmt.Errorf("s3: presign public origin needs a port between 1 and 65535")
		}
	}
	return "https://" + u.Host, nil
}

// effectivePublicOrigin returns the scheme://host[:port] origin of publicly
// reachable signed URLs from already-validated store config: PresignPublicOrigin
// takes precedence, otherwise PresignEndpoint determines the host (with bucket
// prepended for virtual-hosted DNS names, and bare endpoint host for path-style
// or IP literals). Returns "" when neither public presign setting is set.
func effectivePublicOrigin(loc location, presignEndpoint, rewriteOrigin string) string {
	if rewriteOrigin != "" {
		return rewriteOrigin
	}
	if presignEndpoint == "" {
		return ""
	}
	ep, err := url.Parse(presignEndpoint)
	if err != nil || ep.Scheme == "" || ep.Host == "" {
		return ""
	}
	if _, ipErr := netip.ParseAddr(ep.Hostname()); loc.pathStyle || loc.bucket == "" || ipErr == nil {
		return ep.Scheme + "://" + ep.Host
	}
	return ep.Scheme + "://" + loc.bucket + "." + ep.Host
}

// redact drops the input url.Parse quotes back in its error.
func redact(err error) error {
	if ue, ok := err.(*url.Error); ok {
		return ue.Err
	}
	return err
}
