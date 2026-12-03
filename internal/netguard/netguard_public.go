// Package netguard applies a public-destination policy to outbound requests
// whose URLs come from untrusted content.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// Prefixes outside the private and link-local ranges that are not public
// destinations.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// PublicIP reports whether ip is a globally routable unicast address.
func PublicIP(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if !address.IsValid() ||
		address.IsLoopback() ||
		address.IsPrivate() ||
		address.IsLinkLocalUnicast() ||
		address.IsLinkLocalMulticast() ||
		address.IsMulticast() ||
		address.IsUnspecified() {
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// DialPublic resolves the host and connects only to public addresses. The
// resolved address is dialled directly, so a second DNS answer cannot redirect
// the connection.
func DialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{}
	var lastErr error
	for _, address := range resolved {
		if !PublicIP(address.IP) {
			continue
		}
		connection, err := dialer.DialContext(
			ctx,
			network,
			net.JoinHostPort(address.IP.String(), port),
		)
		if err == nil {
			return connection, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("host has no public address")
	}
	return nil, lastErr
}

// NoRedirect refuses every redirect. Callers that need redirects must handle
// them explicitly instead of using this guard.
func NoRedirect(*http.Request, []*http.Request) error {
	return errors.New("redirect refused")
}

// NewClient returns a client that does not use a proxy, does not follow
// redirects, and connects only to public addresses.
func NewClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: NoRedirect,
		Transport: &http.Transport{
			Proxy:       nil,
			DialContext: DialPublic,
		},
	}
}
