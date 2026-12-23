// Package httpexec executes `http.request` jobs for kairos-worker (architecture §6.8):
// an SSRF-safe HTTP client and HMAC-signed callbacks.
//
// The central idea: checking the URL is not enough, because a hostname can
// resolve to a public IP when you check it and to 127.0.0.1 when you connect
// (DNS rebinding). So the authoritative check runs in the dialer's Control
// hook, which sees the exact IP the socket is about to connect to.
package httpexec

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// ErrBlocked is returned (wrapped) whenever a destination is refused.
var ErrBlocked = errors.New("httpexec: destination blocked by SSRF policy")

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // "this network"; 0.0.0.0 reaches localhost on Linux
		"10.0.0.0/8",      // RFC 1918
		"100.64.0.0/10",   // CGNAT (RFC 6598)
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local, incl. cloud metadata 169.254.169.254
		"172.16.0.0/12",   // RFC 1918
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"192.168.0.0/16",  // RFC 1918
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved, incl. 255.255.255.255 broadcast
		"::/128",          // unspecified
		"::1/128",         // loopback
		"64:ff9b::/96",    // NAT64: embeds an IPv4 address
		"64:ff9b:1::/48",  // local-use NAT64
		"100::/64",        // discard-only
		"2001::/32",       // Teredo: embeds an IPv4 address
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4: embeds an IPv4 address
		"fc00::/7",        // unique local (ULA)
		"fe80::/10",       // link-local
		"ff00::/8",        // multicast
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// IsBlocked reports whether connecting to addr is forbidden. IPv4-mapped IPv6
// addresses (::ffff:127.0.0.1) are unmapped first so they cannot sneak past
// the IPv4 rules.
func IsBlocked(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.Zone() != "" { // scoped IPv6 (fe80::1%eth0) is always local
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateURL performs the cheap, pre-connection checks: scheme allow-list,
// no user-info, a host, and no ambiguous numeric hosts. It is defence in
// depth only; the dial-time check is what actually enforces the policy.
func ValidateURL(raw string) (*url.URL, error) {
	u, err := checkShape(raw)
	if err != nil {
		return nil, err
	}
	if addr, err := netip.ParseAddr(u.Hostname()); err == nil && IsBlocked(addr) {
		return nil, fmt.Errorf("%w: %s", ErrBlocked, addr)
	}
	return u, nil
}

// checkShape is ValidateURL minus the literal-IP check. The client uses it on
// every hop and leaves the IP decision to the dialer, so one Policy governs
// literal IPs and resolved names alike.
func checkShape(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: unparseable URL: %v", ErrBlocked, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q not allowed", ErrBlocked, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: user-info in URL not allowed", ErrBlocked)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return u, nil
	}
	// Some resolvers (glibc inet_aton, Windows) accept decimal "2130706433",
	// octal "0177.0.0.1" and hex "0x7f.1" as IPv4. Go's netip does not, so
	// such a host would reach the OS resolver. Refuse anything that is not a
	// canonical IP but looks numeric.
	if looksNumeric(host) {
		return nil, fmt.Errorf("%w: non-canonical numeric host %q", ErrBlocked, host)
	}
	return u, nil
}

func looksNumeric(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "" {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" {
			return false
		}
		s := strings.TrimPrefix(label, "0x")
		for _, c := range s {
			isDigit := c >= '0' && c <= '9'
			isHexLetter := strings.HasPrefix(label, "0x") && c >= 'a' && c <= 'f'
			if !isDigit && !isHexLetter {
				return false
			}
		}
	}
	return true // every label is decimal, octal or 0x-hex
}
