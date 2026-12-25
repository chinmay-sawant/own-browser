package resource

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"
)

const (
	happyEyeballsDelay = 250 * time.Millisecond
	perAttemptTimeout  = 5 * time.Second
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
	lookup        func(context.Context, string, string) ([]netip.Addr, error)
	dial          func(context.Context, string, string) (net.Conn, error)
	fallbackDelay time.Duration
}

// interleaveAddrs orders resolved addresses per RFC 8305 (Happy Eyeballs) so
// IPv6 and IPv4 alternate, preventing a blackholed address family from blocking
// connection setup for the entire timeout.
func interleaveAddrs(ips []netip.Addr) []netip.Addr {
	var v6, v4 []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if ip.Is6() {
			v6 = append(v6, ip)
		} else {
			v4 = append(v4, ip)
		}
	}
	out := make([]netip.Addr, 0, len(v6)+len(v4))
	preferV4 := len(ips) > 0 && !ips[0].Unmap().Is6()
	for len(v6) > 0 || len(v4) > 0 {
		if preferV4 {
			if len(v4) > 0 {
				out = append(out, v4[0])
				v4 = v4[1:]
			}
			if len(v6) > 0 {
				out = append(out, v6[0])
				v6 = v6[1:]
			}
		} else {
			if len(v6) > 0 {
				out = append(out, v6[0])
				v6 = v6[1:]
			}
			if len(v4) > 0 {
				out = append(out, v4[0])
				v4 = v4[1:]
			}
		}
	}
	return out
}

// Resolve once, reject mixed public/private answers, and dial only literals.
// Uses Happy Eyeballs dual-stack racing so an unreachable IPv6 route falls back
// to IPv4 within 250ms instead of stalling for the full request timeout.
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
	if len(ips) == 0 {
		return nil, ErrConnection
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, ErrDestination
		}
	}
	ordered := interleaveAddrs(ips)
	if len(ordered) == 1 {
		return d.dialPinned(ctx, network, ordered[0], port, number)
	}

	delay := d.fallbackDelay
	if delay <= 0 {
		delay = happyEyeballsDelay
	}
	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()

	type dialResult struct {
		conn net.Conn
		err  error
	}
	results := make(chan dialResult, len(ordered))

	startDial := func(ip netip.Addr) {
		go func() {
			attemptCtx, attemptCancel := context.WithTimeout(raceCtx, perAttemptTimeout)
			defer attemptCancel()
			conn, err := d.dialPinned(attemptCtx, network, ip, port, number)
			select {
			case results <- dialResult{conn: conn, err: err}:
			case <-raceCtx.Done():
				if conn != nil {
					conn.Close()
				}
			}
		}()
	}

	started := 0
	completed := 0
	var lastErr error
	startDial(ordered[0])
	started++

	timer := time.NewTimer(delay)
	defer timer.Stop()

	for completed < len(ordered) {
		var timerCh <-chan time.Time
		if started < len(ordered) {
			timerCh = timer.C
		}
		select {
		case res := <-results:
			completed++
			if res.err == nil && res.conn != nil {
				raceCancel()
				return res.conn, nil
			}
			if res.err != nil {
				lastErr = res.err
			}
			if started < len(ordered) {
				startDial(ordered[started])
				started++
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(delay)
			}
		case <-timerCh:
			if started < len(ordered) {
				startDial(ordered[started])
				started++
				if started < len(ordered) {
					timer.Reset(delay)
				}
			}
		case <-ctx.Done():
			raceCancel()
			return nil, ctx.Err()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errorsIsDestination(lastErr) {
		return nil, ErrDestination
	}
	return nil, ErrConnection
}

func (d publicDialer) dialPinned(ctx context.Context, network string, ip netip.Addr, port string, number int) (net.Conn, error) {
	conn, err := d.dial(ctx, network, net.JoinHostPort(ip.String(), port))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || peer.AddrPort().Addr().Unmap() != ip || peer.Port != number {
		conn.Close()
		return nil, ErrDestination
	}
	return conn, nil
}

func errorsIsDestination(err error) bool {
	return err == ErrDestination
}
