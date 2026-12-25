package broker

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// FuzzURLHandling fuzzes untrusted URL validation with bounded inputs (P09.17).
func FuzzURLHandling(f *testing.F) {
	seeds := []string{
		"https://a.test/path?q=1#frag",
		"http://localhost:8080/",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"https://a.test/\r\nX-Injected: 1",
		"https://[::1]/",
		"",
		strings.Repeat("a", 9000),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 16384 {
			return
		}
		u, err := ValidateURL(raw)
		if err == nil {
			if u.Scheme != "http" && u.Scheme != "https" {
				t.Fatalf("disallowed scheme accepted: %q", u.Scheme)
			}
			if u.Hostname() == "" {
				t.Fatalf("empty hostname accepted for %q", raw)
			}
		}
	})
}

// FuzzFragmentParsing fuzzes URL fragment parsing with bounded inputs (P09.17).
func FuzzFragmentParsing(f *testing.F) {
	seeds := []string{
		"#section-1",
		"#hello%20world",
		"#bad%ZZescape",
		"#nul%00byte",
		"#ctrl\nchar",
		strings.Repeat("x", 5000),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 8192 {
			return
		}
		frag, err := ParseFragment(raw)
		if err == nil {
			if strings.ContainsRune(frag, '\x00') {
				t.Fatalf("NUL byte leaked into decoded fragment: %q", frag)
			}
		}
	})
}

// FuzzMutationValidation fuzzes renderer DOM mutation validation (P09.17).
func FuzzMutationValidation(f *testing.F) {
	f.Add(uint64(1), "set_text", "", "hello")
	f.Add(uint64(1), "set_attr", "onclick", "alert(1)")
	f.Add(uint64(1), "set_attr", "srcdoc", "<script>")
	f.Add(uint64(0), "set_text", "", "bad-node-id")
	f.Add(uint64(2), "set_attr", "class", "btn")
	f.Fuzz(func(t *testing.T, nodeID uint64, kind, name, val string) {
		if len(val) > 8192 || len(name) > 512 {
			return
		}
		m := DOMMutation{
			TargetNodeID: nodeID,
			Kind:         kind,
			Name:         name,
			Value:        val,
		}
		err := ValidateDOMMutation(m)
		if err == nil {
			if nodeID == 0 {
				t.Fatal("zero nodeID accepted")
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "on") && (kind == "set_attr" || kind == "remove_attr") {
				t.Fatalf("event handler attribute accepted: %q", name)
			}
		}
	})
}

// FuzzIPCDecoding fuzzes framed control reads and envelope decoding (P09.17).
func FuzzIPCDecoding(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0})
	f.Add([]byte{0, 1, 0, 1, 'a'})
	f.Add([]byte(`{"version":1,"tab_id":"t1","document_id":"d1","session_token":"tok","op":"log"}`))
	f.Add([]byte(`{"version":1,"tab_id":"t1","document_id":"d1","session_token":"tok","op":"log"}trailing`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MaxControlSize+16 {
			return
		}
		_, _ = ReadControl(bytes.NewReader(data))
		_, _ = DecodeEnvelope(data)
	})
}

// TestRegressionFuzzCorpus runs deterministic minimized regression cases for P09.17.
func TestRegressionFuzzCorpus(t *testing.T) {
	// URL regressions
	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"data:text/html,hi",
		"https://a.test/\r\nInjected: 1",
		"https:///missing-host",
	} {
		if _, err := ValidateURL(bad); err == nil {
			t.Fatalf("expected ValidateURL(%q) to fail", bad)
		}
	}

	// Fragment regressions
	for _, bad := range []string{
		"#bad%ZZ",
		"#nul%00byte",
		"#ctrl\x07bell",
	} {
		if _, err := ParseFragment(bad); err == nil {
			t.Fatalf("expected ParseFragment(%q) to fail", bad)
		}
	}

	// Mutation regressions
	badMutations := []DOMMutation{
		{TargetNodeID: 0, Kind: "set_text", Value: "hi"},
		{TargetNodeID: 1, Kind: "set_attr", Name: "ONCLICK", Value: "pwn()"},
		{TargetNodeID: 1, Kind: "set_attr", Name: "srcdoc", Value: "<p>"},
		{TargetNodeID: 1, Kind: "set_attr", Name: "data-x", Value: "has\x00nul"},
		{TargetNodeID: 1, Kind: "inject_script", Value: "1"},
	}
	for _, m := range badMutations {
		if err := ValidateDOMMutation(m); err == nil {
			b, _ := json.Marshal(m)
			t.Fatalf("expected ValidateDOMMutation(%s) to fail", b)
		}
	}

	// IPC decoding regressions
	for _, bad := range []string{
		``,
		`{}`,
		`{"version":1,"tab_id":"t1","document_id":"d1","session_token":"s","op":"log"}{"extra":1}`,
		`{"version":1,"tab_id":"t1","document_id":"d1","session_token":"s","op":"log","forged":true}`,
	} {
		if _, err := DecodeEnvelope([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeEnvelope(%q) to fail", bad)
		}
	}
}
