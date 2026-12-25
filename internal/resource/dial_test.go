package resource

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAddressPolicy(t *testing.T) {
	for _, address := range []string{
		"0.0.0.0", "10.0.0.1", "100.64.1.1", "127.0.0.1", "169.254.169.254", "172.16.1.2",
		"192.168.1.1", "192.0.2.3", "198.18.1.1", "224.0.0.1", "255.255.255.255",
		"::", "::1", "fc00::1", "fe80::1", "ff02::1", "::ffff:10.0.0.1", "2001:db8::1",
		"64:ff9b::a00:1", "2002:7f00:1::1",
	} {
		if public(netip.MustParseAddr(address)) {
			t.Errorf("allowed %s", address)
		}
	}
	for _, address := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(address)) {
			t.Errorf("rejected %s", address)
		}
	}
}

type testPeer struct {
	net.Conn
	remote *net.TCPAddr
}

func (p testPeer) RemoteAddr() net.Addr { return p.remote }

func TestPinnedPeer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []netip.Addr
		remote  string
		dials   int
		want    error
	}{
		{"mixed", []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("::1")}, "", 0, ErrDestination},
		{"private peer", []netip.Addr{netip.MustParseAddr("8.8.8.8")}, "127.0.0.1", 1, ErrDestination},
		{"different peer", []netip.Addr{netip.MustParseAddr("8.8.8.8")}, "1.1.1.1", 1, ErrDestination},
		{"pinned", []netip.Addr{netip.MustParseAddr("8.8.8.8")}, "8.8.8.8", 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookups, dials := 0, 0
			d := publicDialer{
				lookup: func(context.Context, string, string) ([]netip.Addr, error) {
					lookups++
					return tc.answers, nil
				},
				dial: func(_ context.Context, _, addr string) (net.Conn, error) {
					dials++
					if addr != "8.8.8.8:443" {
						t.Fatalf("unverified dial %q", addr)
					}
					client, server := net.Pipe()
					t.Cleanup(func() { server.Close() })
					return testPeer{client, &net.TCPAddr{IP: net.ParseIP(tc.remote), Port: 443}}, nil
				},
			}
			conn, err := d.connect(t.Context(), "tcp", "a.test:443")
			if conn != nil {
				conn.Close()
			}
			if lookups != 1 || dials != tc.dials || !errors.Is(err, tc.want) {
				t.Fatalf("lookups %d, dials %d, err %v", lookups, dials, err)
			}
		})
	}
}

// Serve one HTTP response entirely over an in-memory connection. The
// transport still parses wire headers and decompresses the response.
func wireConn(raw string) net.Conn {
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		req, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			return
		}
		req.Body.Close()
		io.WriteString(server, raw)
	}()
	return client
}

func loadWire(t *testing.T, raw string) (Response, error) {
	t.Helper()
	c := NewClient()
	transport := c.http.Transport.(*http.Transport)
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return wireConn(raw), nil
	}
	return c.Load(t.Context(), target(t, "http://a.test/"))
}

func TestWireHeaderLimit(t *testing.T) {
	const start = "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nX-Pad: "
	const end = "\r\n\r\n"
	for _, n := range []int{maxHeader, maxHeader + 1} {
		raw := start + strings.Repeat("p", n-len(start)-len(end)) + end
		_, err := loadWire(t, raw)
		if (err == nil) != (n == maxHeader) {
			t.Errorf("%d header bytes, error %v", n, err)
		}
	}
}

func TestBlockedDNSRedirect(t *testing.T) {
	var attempts atomic.Int32
	d := publicDialer{
		lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			if host == "a.test" {
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		},
		dial: func(context.Context, string, string) (net.Conn, error) {
			attempts.Add(1)
			conn := wireConn("HTTP/1.1 302 Found\r\nLocation: http://b.test/secret\r\nContent-Length: 0\r\n\r\n")
			return testPeer{conn, &net.TCPAddr{IP: net.ParseIP("8.8.8.8"), Port: 80}}, nil
		},
	}
	c := NewClient()
	c.http.Transport.(*http.Transport).DialContext = d.connect
	_, err := c.Load(t.Context(), target(t, "http://a.test"))
	if !errors.Is(err, ErrDestination) || attempts.Load() != 1 {
		t.Fatalf("err=%v, total dials %d, want only the first", err, attempts.Load())
	}
}

func TestUntrustedCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent HTTP before certificate verification")
	}))
	defer server.Close()
	c := NewClient()
	// Only redirect this test dial to the ephemeral TLS fixture. Keep
	// the production transport's real certificate and name verification.
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	_, err := c.Load(t.Context(), target(t, "https://a.test"))
	if !errors.Is(err, ErrTLS) {
		t.Fatalf("certificate error = %v", err)
	}
}

func TestHappyEyeballsFallback(t *testing.T) {
	v6Canceled := make(chan struct{}, 1)
	d := publicDialer{
		fallbackDelay: 25 * time.Millisecond,
		lookup: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{
				netip.MustParseAddr("2606:4700:4700::1111"),
				netip.MustParseAddr("8.8.8.8"),
			}, nil
		},
		dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if addr == "[2606:4700:4700::1111]:443" {
				<-ctx.Done()
				v6Canceled <- struct{}{}
				return nil, ctx.Err()
			}
			conn, peer := net.Pipe()
			t.Cleanup(func() { peer.Close() })
			return testPeer{conn, &net.TCPAddr{IP: net.ParseIP("8.8.8.8"), Port: 443}}, nil
		},
	}
	start := time.Now()
	conn, err := d.connect(t.Context(), "tcp", "example.com:443")
	if err != nil {
		t.Fatalf("Happy Eyeballs fallback failed: %v", err)
	}
	defer conn.Close()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Happy Eyeballs took too long: %v", elapsed)
	}
	select {
	case <-v6Canceled:
	case <-time.After(time.Second):
		t.Fatal("losing IPv6 dial was not canceled after IPv4 won")
	}
}
