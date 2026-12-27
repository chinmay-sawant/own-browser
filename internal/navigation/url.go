// Package navigation validates HTTP URLs and owns a tab's committed history.
package navigation

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

var hosts = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.VerifyDNSLength(true))

// Parse requires an absolute HTTP(S) URL. Network policy checks the resolved
// addresses separately at connection time.
func Parse(raw string) (*url.URL, error) {
	u, err := parseReference(raw)
	if err != nil {
		return nil, err
	}
	return validate(u)
}

// Resolve applies the document base before validating the destination.
func Resolve(base *url.URL, href string) (*url.URL, error) {
	ref, err := parseReference(href)
	if err != nil {
		return nil, err
	}
	if base == nil || !base.IsAbs() {
		return nil, errors.New("missing absolute document base")
	}
	return validate(base.ResolveReference(ref))
}

func parseReference(raw string) (*url.URL, error) {
	if strings.ContainsFunc(raw, unicode.IsControl) || strings.Contains(raw, "\\") {
		return nil, errors.New("invalid URL character")
	}
	ref, err := url.Parse(raw)
	if err != nil || (strings.HasPrefix(raw, "//") && ref.Host == "") {
		// url.Parse errors can contain a full URL, including credentials.
		return nil, errors.New("invalid URL")
	}
	return ref, nil
}

func validate(u *url.URL) (*url.URL, error) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("expected an HTTP or HTTPS URL")
	}
	if u.User != nil {
		return nil, errors.New("URL credentials are not supported")
	}

	host, port := u.Hostname(), u.Port()
	if host == "" || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid URL authority")
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return nil, errors.New("invalid IPv6 host")
		}
		u.Host = "[" + addr.String() + "]"
	} else {
		ascii, err := hosts.ToASCII(host)
		if err != nil || ascii == "" || ascii == "." {
			return nil, errors.New("invalid URL host")
		}
		u.Host = ascii
	}
	if port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return nil, errors.New("invalid URL port")
		}
		u.Host += ":" + port
	}
	return u, nil
}

// SameDocument compares two validated destinations without their fragments.
func SameDocument(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	left, right := *a, *b
	left.Fragment, left.RawFragment = "", ""
	right.Fragment, right.RawFragment = "", ""
	return left.String() == right.String()
}
