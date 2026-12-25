package policy

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ErrOpaqueOrigin is returned when a URL cannot produce a canonical tuple origin.
var ErrOpaqueOrigin = errors.New("opaque or unsupported origin")

// Origin is a canonical, non-opaque tuple origin (scheme, host, port).
// It is comparable and safe to use as a map key.
type Origin struct {
	scheme string
	host   string
	port   uint16
}

// PersistentKey scopes durable per-origin storage to a single browser profile.
// Keeping it distinct from SessionKey prevents cross-scope map lookups at compile time.
type PersistentKey struct {
	profile uint64
	site    Origin
}

// SessionKey scopes per-tab session storage to a profile, top-level tab, and origin.
type SessionKey struct {
	owner PersistentKey
	tab   uint64
}

// OriginFromURL derives a canonical tuple Origin from u.
// Only http and https URLs with a non-empty host and valid port are accepted.
// Opaque URLs and unsupported schemes return ErrOpaqueOrigin.
func OriginFromURL(u *url.URL) (Origin, error) {
	if u == nil || u.Opaque != "" {
		return Origin{}, ErrOpaqueOrigin
	}
	scheme := strings.ToLower(u.Scheme)
	var defaultPort uint16
	switch scheme {
	case "http":
		defaultPort = 80
	case "https":
		defaultPort = 443
	default:
		return Origin{}, ErrOpaqueOrigin
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " \t\r\n/") {
		return Origin{}, ErrOpaqueOrigin
	}
	port := defaultPort
	if rawPort := u.Port(); rawPort != "" {
		n, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || n == 0 {
			return Origin{}, ErrOpaqueOrigin
		}
		port = uint16(n)
	}
	return Origin{
		scheme: scheme,
		host:   host,
		port:   port,
	}, nil
}

// ParseOrigin parses raw as a URL and returns its canonical Origin.
func ParseOrigin(raw string) (Origin, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Origin{}, ErrOpaqueOrigin
	}
	return OriginFromURL(u)
}

func (o Origin) Scheme() string { return o.scheme }
func (o Origin) Host() string   { return o.host }
func (o Origin) Port() uint16   { return o.port }
func (o Origin) IsZero() bool   { return o.scheme == "" || o.host == "" || o.port == 0 }

// String formats the origin in canonical serialized form, omitting default ports.
func (o Origin) String() string {
	if o.IsZero() {
		return "null"
	}
	host := o.host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if (o.scheme == "http" && o.port == 80) || (o.scheme == "https" && o.port == 443) {
		return o.scheme + "://" + host
	}
	return o.scheme + "://" + net.JoinHostPort(o.host, strconv.Itoa(int(o.port)))
}

// NewPersistentKey constructs a PersistentKey for a non-opaque origin.
func NewPersistentKey(profile uint64, site Origin) (PersistentKey, error) {
	if site.IsZero() {
		return PersistentKey{}, ErrOpaqueOrigin
	}
	return PersistentKey{profile: profile, site: site}, nil
}

func (k PersistentKey) Profile() uint64 { return k.profile }
func (k PersistentKey) Origin() Origin  { return k.site }
func (k PersistentKey) IsZero() bool    { return k.site.IsZero() }
func (k PersistentKey) String() string  { return fmt.Sprintf("p%d|%s", k.profile, k.site.String()) }

// NewSessionKey constructs a SessionKey for a non-opaque origin and non-zero tab ID.
func NewSessionKey(profile, tab uint64, site Origin) (SessionKey, error) {
	if tab == 0 {
		return SessionKey{}, errors.New("session key requires non-zero tab id")
	}
	owner, err := NewPersistentKey(profile, site)
	if err != nil {
		return SessionKey{}, err
	}
	return SessionKey{owner: owner, tab: tab}, nil
}

func (k SessionKey) Owner() PersistentKey { return k.owner }
func (k SessionKey) Profile() uint64      { return k.owner.profile }
func (k SessionKey) Tab() uint64          { return k.tab }
func (k SessionKey) Origin() Origin       { return k.owner.site }
func (k SessionKey) IsZero() bool         { return k.tab == 0 || k.owner.IsZero() }
func (k SessionKey) String() string {
	return fmt.Sprintf("p%d|t%d|%s", k.owner.profile, k.tab, k.owner.site.String())
}
