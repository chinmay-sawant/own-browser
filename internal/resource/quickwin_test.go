package resource

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestClientAttemptsHTTP2(t *testing.T) {
	if !NewClient().http.Transport.(*http.Transport).ForceAttemptHTTP2 {
		t.Fatal("HTTP/2 is off with a custom dialer")
	}
}

func TestMetaCharset(t *testing.T) {
	for _, src := range []string{
		"<meta charset=windows-1252>caf\xe9",
		"<meta http-equiv=\"Content-Type\" content=\"text/html; charset=windows-1252\">caf\xe9",
	} {
		got, err := decode(strings.NewReader(src), "")
		if err != nil || !strings.HasSuffix(got, "café") {
			t.Errorf("decode(%q) = %q, %v", src, got, err)
		}
	}
	if _, err := decode(strings.NewReader("caf\xe9"), ""); !errors.Is(err, ErrCharset) {
		t.Errorf("undeclared bytes: %v", err)
	}
}

func TestRecoverTurnsPanicIntoError(t *testing.T) {
	run := func() (err error) {
		defer Recover("test", &err)
		panic("boom")
	}
	if run() == nil {
		t.Fatal("panic did not become an error")
	}
}
