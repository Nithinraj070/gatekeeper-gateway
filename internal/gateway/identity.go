package gateway

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type clientKey struct{}

func clientFromContext(ctx context.Context) string {
	ip, _ := ctx.Value(clientKey{}).(string)
	return ip
}

func parseCIDRs(values []string, trusted bool) ([]netip.Prefix, error) {
	if len(values) > 32 {
		return nil, fmt.Errorf("expected at most 32 CIDRs")
	}
	out := make([]netip.Prefix, 0, len(values))
	seen := map[netip.Prefix]bool{}
	for _, value := range values {
		p, err := netip.ParsePrefix(value)
		if err != nil || p.Addr().Is4In6() || p != p.Masked() || seen[p] || (trusted && p.Bits() == 0) {
			return nil, fmt.Errorf("CIDRs must be unique, canonical networks (never trust /0)")
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

func containsIP(ranges []netip.Prefix, ip netip.Addr) bool {
	for _, p := range ranges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// clientAddress trusts X-Forwarded-For only from a configured socket peer.
// Walk the chain from right to left and stop at the first untrusted address.
// Any farther-left claims are untrusted and are ignored.
func clientAddress(r *http.Request, trusted []netip.Prefix) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || peer.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("invalid peer address")
	}
	peer = peer.Unmap()
	if !containsIP(trusted, peer) {
		return peer, nil
	}
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return peer, nil
	}
	raw := strings.Join(values, ",")
	if len(raw) > 4096 {
		return netip.Addr{}, fmt.Errorf("forwarded chain too long")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return netip.Addr{}, fmt.Errorf("too many forwarded hops")
	}
	for i := len(parts) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil || hop.Zone() != "" {
			return netip.Addr{}, fmt.Errorf("invalid forwarded hop")
		}
		peer = hop.Unmap()
		if !containsIP(trusted, peer) {
			break
		}
	}
	return peer, nil
}
