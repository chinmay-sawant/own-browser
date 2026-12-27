package navigation

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"https://A.TEST", "https://a.test"},
		{"http://127.0.0.1:8080/page", "http://127.0.0.1:8080/page"},
		{"https://[2001:db8::1]:443/", "https://[2001:db8::1]:443/"},
		{"https://bücher.test/one%20two", "https://xn--bcher-kva.test/one%20two"},
		{"https://a.test/a%2Fb?query=1#heading", "https://a.test/a%2Fb?query=1#heading"},
	} {
		if got := address(t, tt.raw).String(); got != tt.want {
			t.Errorf("Parse(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestParseRejectsInvalidDestinations(t *testing.T) {
	for _, raw := range []string{
		"", "a.test/path", "/path", "//a.test", "data:text/html,hi", "javascript:void(0)", "file:///tmp/doc",
		"https:opaque", "http:///missing", "http://:80/path", "https://a.test:", "https://a.test:65536",
		"https://a.test:0", "https://a.test:n", "https://.", "https://a..test", "https://-example.test",
		"https://[example.test]", "http://[::1%25zone]/", "https://a.test/a\nb", "https://a.test/?x=\t",
		"https://a.test/\x7f", "https://a.test/back\\slash", "https://a.test/%zz", "https://@a.test",
		"https://user:secret@a.test/", "https://user:secret@a.test:bad/",
	} {
		if u, err := Parse(raw); err == nil || u != nil {
			t.Errorf("accepted invalid URL %q", raw)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("reported credentials: %v", err)
		}
	}
}

func TestResolve(t *testing.T) {
	base := address(t, "https://a.test/book/index.html")
	for _, tt := range []struct{ href, want string }{
		{"next.html", "https://a.test/book/next.html"},
		{"../notes/index.html", "https://a.test/notes/index.html"},
		{"/start", "https://a.test/start"},
		{"?page=2", "https://a.test/book/index.html?page=2"},
		{"#heading", "https://a.test/book/index.html#heading"},
		{"//b.test/index.html", "https://b.test/index.html"},
		{"https://b.test/absolute", "https://b.test/absolute"},
	} {
		got, err := Resolve(base, tt.href)
		if err != nil || got.String() != tt.want {
			t.Errorf("Resolve(%q) = %v, %v, want %q", tt.href, got, err, tt.want)
		}
	}

	notes, err := Resolve(base, "../notes/")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Resolve(notes, "index.html")
	if err != nil || got.String() != "https://a.test/notes/index.html" {
		t.Fatalf("relative document base = %v, %v", got, err)
	}

	for _, href := range []string{"javascript:alert(1)", "//user@a.test", "file:///tmp", "///b.test", "#bad\tanchor"} {
		if _, err := Resolve(base, href); err == nil {
			t.Errorf("accepted href %q", href)
		}
	}
	if _, err := Resolve(nil, "next"); err == nil {
		t.Fatal("resolved link without a base")
	}
}

func TestSameDocument(t *testing.T) {
	start := address(t, "https://a.test/a%2Fb?q=1#first")
	if !SameDocument(start, address(t, "https://a.test/a%2Fb?q=1#second")) {
		t.Fatal("different fragments forced a new document")
	}
	for _, other := range []string{"https://b.test/a%2Fb?q=1", "https://a.test/a/b?q=1", "https://a.test/a%2Fb?q=2"} {
		if SameDocument(start, address(t, other)) {
			t.Errorf("incorrectly reused document for %q", other)
		}
	}
	if start.Fragment != "first" {
		t.Fatal("comparison edited source URL")
	}
}

func TestFragmentAtSiteRoot(t *testing.T) {
	root := address(t, "https://a.test")
	target, err := Resolve(root, "#heading")
	if err != nil {
		t.Fatal(err)
	}
	if !SameDocument(root, target) || SameDocument(nil, target) {
		t.Fatalf("incorrect document identity for %q and %q", root, target)
	}
}
