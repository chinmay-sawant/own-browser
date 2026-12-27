package policy

import (
	"errors"
	"net/url"
	"testing"
)

func TestOriginCanonical(t *testing.T) {
	t.Run("equivalent_origins", func(t *testing.T) {
		cases := []struct {
			name string
			a, b string
			want string
		}{
			{"https_implicit_and_explicit_443", "https://a.test/book/", "https://a.test:443/other", "https://a.test"},
			{"http_implicit_and_explicit_80", "http://a.test/a", "http://a.test:80/b", "http://a.test"},
			{"case_normalized", "HTTPS://A.TEST:443/path", "https://a.test/", "https://a.test"},
			{"credentials_ignored_for_tuple", "https://user:pass@a.test/book/", "https://a.test/", "https://a.test"},
			{"ipv6_default_port", "https://[2001:db8::1]:443/x", "https://[2001:DB8::1]/y", "https://[2001:db8::1]"},
			{"custom_port_preserved", "https://a.test:8443/a", "https://a.test:8443/b", "https://a.test:8443"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				oa, err := ParseOrigin(tc.a)
				if err != nil {
					t.Fatalf("ParseOrigin(%q) unexpected error: %v", tc.a, err)
				}
				ob, err := ParseOrigin(tc.b)
				if err != nil {
					t.Fatalf("ParseOrigin(%q) unexpected error: %v", tc.b, err)
				}
				if oa != ob {
					t.Fatalf("expected equal origins: %+v != %+v", oa, ob)
				}
				if oa.String() != tc.want {
					t.Fatalf("Origin.String() = %q, want %q", oa.String(), tc.want)
				}
			})
		}
	})

	t.Run("distinct_origins", func(t *testing.T) {
		cases := []struct {
			name string
			a, b string
		}{
			{"https_443_vs_8443", "https://a.test/", "https://a.test:8443/"},
			{"explicit_443_vs_8443", "https://a.test:443/", "https://a.test:8443/"},
			{"http_vs_https", "http://a.test/", "https://a.test/"},
			{"http_443_vs_https_443", "http://a.test:443/", "https://a.test:443/"},
			{"different_hosts", "https://a.test/", "https://b.test/"},
			{"subdomain_distinct", "https://sub.a.test/", "https://a.test/"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				oa, err := ParseOrigin(tc.a)
				if err != nil {
					t.Fatalf("ParseOrigin(%q) unexpected error: %v", tc.a, err)
				}
				ob, err := ParseOrigin(tc.b)
				if err != nil {
					t.Fatalf("ParseOrigin(%q) unexpected error: %v", tc.b, err)
				}
				if oa == ob {
					t.Fatalf("expected distinct origins, both were %+v", oa)
				}
			})
		}
	})

	t.Run("opaque_and_unsupported_rejected", func(t *testing.T) {
		bad := []string{
			"",
			"about:blank",
			"data:text/html,<h1>hi</h1>",
			"javascript:alert(1)",
			"file:///etc/passwd",
			"blob:https://a.test/1234",
			"ftp://a.test/file",
			"https:///no-host",
			"https://a.test:0/",
			"https://a.test:70000/",
		}
		for _, raw := range bad {
			if o, err := ParseOrigin(raw); !errors.Is(err, ErrOpaqueOrigin) {
				t.Fatalf("ParseOrigin(%q) = (%+v, %v), want ErrOpaqueOrigin", raw, o, err)
			}
		}
		if _, err := OriginFromURL(nil); !errors.Is(err, ErrOpaqueOrigin) {
			t.Fatalf("OriginFromURL(nil) = %v, want ErrOpaqueOrigin", err)
		}
		opaque := &url.URL{Scheme: "https", Opaque: "opaque-value"}
		if _, err := OriginFromURL(opaque); !errors.Is(err, ErrOpaqueOrigin) {
			t.Fatalf("OriginFromURL(opaque) = %v, want ErrOpaqueOrigin", err)
		}
	})
}

func TestKeyDistinctness(t *testing.T) {
	oImplicit, err := ParseOrigin("https://a.test/book/")
	if err != nil {
		t.Fatal(err)
	}
	oExplicit, err := ParseOrigin("https://a.test:443/other/")
	if err != nil {
		t.Fatal(err)
	}
	o8443, err := ParseOrigin("https://a.test:8443/book/")
	if err != nil {
		t.Fatal(err)
	}

	pk1, err := NewPersistentKey(1, oImplicit)
	if err != nil {
		t.Fatal(err)
	}
	pk2, err := NewPersistentKey(1, oExplicit)
	if err != nil {
		t.Fatal(err)
	}
	pk8443, err := NewPersistentKey(1, o8443)
	if err != nil {
		t.Fatal(err)
	}
	pkOtherProfile, err := NewPersistentKey(2, oImplicit)
	if err != nil {
		t.Fatal(err)
	}

	if pk1 != pk2 {
		t.Fatalf("implicit and explicit 443 PersistentKeys must match: %v != %v", pk1, pk2)
	}
	if pk1 == pk8443 {
		t.Fatalf("443 and 8443 PersistentKeys must differ")
	}
	if pk1 == pkOtherProfile {
		t.Fatalf("different profiles must produce distinct PersistentKeys")
	}

	skTab1, err := NewSessionKey(1, 10, oImplicit)
	if err != nil {
		t.Fatal(err)
	}
	skTab1Explicit, err := NewSessionKey(1, 10, oExplicit)
	if err != nil {
		t.Fatal(err)
	}
	skTab2, err := NewSessionKey(1, 11, oImplicit)
	if err != nil {
		t.Fatal(err)
	}

	if skTab1 != skTab1Explicit {
		t.Fatalf("same tab and canonical origin SessionKeys must match")
	}
	if skTab1 == skTab2 {
		t.Fatalf("different tabs must produce distinct SessionKeys")
	}
	if skTab1.Owner() != pk1 {
		t.Fatalf("SessionKey.Owner() = %v, want %v", skTab1.Owner(), pk1)
	}

	if _, err := NewPersistentKey(1, Origin{}); !errors.Is(err, ErrOpaqueOrigin) {
		t.Fatalf("expected ErrOpaqueOrigin for zero Origin, got %v", err)
	}
	if _, err := NewSessionKey(1, 0, oImplicit); err == nil {
		t.Fatalf("expected error for zero tab ID")
	}
}
