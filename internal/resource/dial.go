package resource

import (
	"context"
	"net"
	"net/netip"
	"strconv"
)

// Special-use ranges that IsGlobalUnicast and IsPrivate do not exclude.
// Limit native IPv6 to global unicast allocations in 2000::/3. This also
// excludes translation prefixes that can embed private IPv4 destinations.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range special {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

type publicDialer struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
}

// Resolve once, reject mixed public/private answers, and dial only literals.
// No HTTP request or TLS handshake is sent before validating the connected peer.
func (d publicDialer) connect(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrAddress
	}
	number, err := strconv.Atoi(port)
	if err != nil || number <= 0 || number > 65535 {
		return nil, ErrAddress
	}
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	ips, err := d.lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, ErrDestination
		}
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		conn, err := d.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		peer, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok || peer.AddrPort().Addr().Unmap() != ip || peer.Port != number {
			conn.Close()
			return nil, ErrDestination
		}
		return conn, nil
	}
	return nil, ErrConnection
}
