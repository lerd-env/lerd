package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// originHost is a hostname (punycode for international names, as browsers send
// it) or a bracketed IPv6 address, with an optional port. No wildcards.
var originHost = regexp.MustCompile(`^([a-z0-9._-]+|\[[0-9a-f:.]+\])(:[0-9]+)?$`)

// NormalizeOrigin returns raw the way a browser writes it in an Origin header:
// lowercase, no trailing slash, no default port. Anything that does not name
// exactly one http or https origin is an error.
func NormalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.ToLower(strings.TrimSpace(raw)))
	if err != nil {
		return "", fmt.Errorf("%q is not an origin: %w", raw, err)
	}
	defaultPort := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
	if defaultPort == "" || !originHost.MatchString(u.Host) {
		return "", fmt.Errorf("%q is not an origin such as https://lerd.example.com", raw)
	}
	origin := u.Scheme + "://" + u.Host
	if u.String() != origin && u.String() != origin+"/" {
		return "", fmt.Errorf("%q has more than a scheme, host and port", raw)
	}
	// Browsers write an IPv6 host in its shortest form.
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.Is6() {
		origin = u.Scheme + "://[" + ip.String() + "]"
		if port := u.Port(); port != "" {
			origin += ":" + port
		}
	}
	return strings.TrimSuffix(origin, defaultPort), nil
}
