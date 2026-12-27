package broker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

type countingReader struct {
	r    io.Reader
	read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

func framePrefix(n uint32, body []byte) []byte {
	var buf bytes.Buffer
	var p [4]byte
	binary.BigEndian.PutUint32(p[:], n)
	buf.Write(p[:])
	buf.Write(body)
	return buf.Bytes()
}

// TestControlFramingBounds verifies P09.18:
// 0, 1, 65536, and 65537 byte declarations using bytes.NewReader,
// confirming oversized inputs fail before any body read.
func TestControlFramingBounds(t *testing.T) {
	t.Run("zero_length_rejected_before_body_read", func(t *testing.T) {
		cr := &countingReader{r: bytes.NewReader(framePrefix(0, []byte("should-not-be-read")))}
		if _, err := ReadControl(cr); !errors.Is(err, ErrInvalidControlSize) {
			t.Fatalf("expected ErrInvalidControlSize for 0, got %v", err)
		}
		if cr.read != 4 {
			t.Fatalf("expected exactly 4 prefix bytes read, got %d", cr.read)
		}
	})

	t.Run("one_byte_accepted", func(t *testing.T) {
		cr := &countingReader{r: bytes.NewReader(framePrefix(1, []byte{'x'}))}
		got, err := ReadControl(cr)
		if err != nil {
			t.Fatalf("expected 1-byte frame to succeed, got %v", err)
		}
		if len(got) != 1 || got[0] != 'x' {
			t.Fatalf("unexpected 1-byte payload: %q", got)
		}
	})

	t.Run("max_65536_accepted", func(t *testing.T) {
		payload := bytes.Repeat([]byte{'a'}, MaxControlSize)
		cr := &countingReader{r: bytes.NewReader(framePrefix(MaxControlSize, payload))}
		got, err := ReadControl(cr)
		if err != nil {
			t.Fatalf("expected 65536-byte frame to succeed, got %v", err)
		}
		if len(got) != MaxControlSize {
			t.Fatalf("expected %d bytes, got %d", MaxControlSize, len(got))
		}
	})

	t.Run("oversized_65537_rejected_before_body_read", func(t *testing.T) {
		body := bytes.Repeat([]byte{'b'}, 1024)
		cr := &countingReader{r: bytes.NewReader(framePrefix(MaxControlSize+1, body))}
		if _, err := ReadControl(cr); !errors.Is(err, ErrInvalidControlSize) {
			t.Fatalf("expected ErrInvalidControlSize for 65537, got %v", err)
		}
		if cr.read != 4 {
			t.Fatalf("oversized input must fail before any body read: read %d bytes", cr.read)
		}
	})
}

// TestTruncatedPipeReleasesPendingOps verifies P09.19:
// closing a test pipe mid-message reports a truncated message and releases pending operations.
func TestTruncatedPipeReleasesPendingOps(t *testing.T) {
	opStarted := make(chan struct{})
	opCanceled := make(chan struct{})

	router := NewResourceRouter(func(ctx context.Context, method string, target *url.URL, headers http.Header) (RawNetworkResponse, error) {
		close(opStarted)
		<-ctx.Done()
		close(opCanceled)
		return RawNetworkResponse{}, ctx.Err()
	})
	b := New(router)
	origin, _ := url.Parse("https://a.test/")
	sess, err := b.AssignDocument("tab-1", origin, nil)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- b.HandleControlStream(context.Background(), "tab-1", pr, nil)
	}()

	// Send a valid fetch message that blocks in the transport.
	fetchPayload, _ := json.Marshal(FetchRequest{
		URL:  "https://a.test/slow",
		Kind: policy.ResourceFetch,
	})
	envBytes, err := EncodeEnvelope(Envelope{
		Version:      ProtocolVersion,
		RequestID:    1,
		TabID:        sess.TabID,
		DocumentID:   sess.DocumentID,
		Generation:   sess.Generation,
		SessionToken: sess.SessionToken,
		Op:           OpFetchResource,
		Payload:      fetchPayload,
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	if err := WriteControl(pw, envBytes); err != nil {
		t.Fatalf("WriteControl: %v", err)
	}

	// Wait until the pending operation is active.
	select {
	case <-opStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pending operation to start")
	}

	// Write a truncated second frame (declares 200 bytes, writes 10) and close pipe mid-message.
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], 200)
	_, _ = pw.Write(prefix[:])
	_, _ = pw.Write([]byte("partial-10"))
	_ = pw.Close()

	select {
	case err := <-done:
		if !errors.Is(err, ErrTruncatedMessage) {
			t.Fatalf("expected ErrTruncatedMessage, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream handler to exit")
	}

	select {
	case <-opCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("pending operation was not canceled on truncated pipe")
	}
	if got := b.ActiveOpCount(); got != 0 {
		t.Fatalf("expected 0 active ops after truncated pipe, got %d", got)
	}
}

// TestBrokerRejectsMalformedCrossTabStaleAndForged verifies P09.02, P09.03, and P09.20.
func TestBrokerRejectsMalformedCrossTabStaleAndForged(t *testing.T) {
	b := New(nil)
	originA, _ := url.Parse("https://a.test/")
	originB, _ := url.Parse("https://b.test/")

	sess1, err := b.AssignDocument("tab-1", originA, nil)
	if err != nil {
		t.Fatalf("AssignDocument tab-1: %v", err)
	}
	_, err = b.AssignDocument("tab-2", originB, nil)
	if err != nil {
		t.Fatalf("AssignDocument tab-2: %v", err)
	}

	// 1. Malformed JSON / wrong version / unknown op
	if _, err := DecodeEnvelope([]byte(`{"version":99,"tab_id":"tab-1","document_id":"d","session_token":"t","op":"log"}`)); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
	}
	if _, err := DecodeEnvelope([]byte(`{"version":1,"tab_id":"tab-1","document_id":"d","session_token":"t","op":"exec_shell"}`)); !errors.Is(err, ErrUnknownOp) {
		t.Fatalf("expected ErrUnknownOp, got %v", err)
	}
	if _, err := DecodeEnvelope([]byte(`{"version":1,"unknown_field":true}`)); !errors.Is(err, ErrMalformedEnvelope) {
		t.Fatalf("expected ErrMalformedEnvelope for unknown field, got %v", err)
	}

	// 2. Cross-tab message rejected
	if _, err := b.HandleEnvelope(context.Background(), "tab-2", Envelope{
		Version:      ProtocolVersion,
		TabID:        "tab-1",
		DocumentID:   sess1.DocumentID,
		Generation:   sess1.Generation,
		SessionToken: sess1.SessionToken,
		Op:           OpLog,
	}); !errors.Is(err, ErrCrossTabMessage) {
		t.Fatalf("expected ErrCrossTabMessage, got %v", err)
	}

	// 3. Forged origin rejected
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:       ProtocolVersion,
		TabID:         sess1.TabID,
		DocumentID:    sess1.DocumentID,
		Generation:    sess1.Generation,
		SessionToken:  sess1.SessionToken,
		Op:            OpStorageRead,
		ClaimedOrigin: "https://b.test",
		Payload:       json.RawMessage(`{"key":"k"}`),
	}); !errors.Is(err, ErrForgedOrigin) {
		t.Fatalf("expected ErrForgedOrigin, got %v", err)
	}

	// 4. Forged storage key namespace rejected
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:      ProtocolVersion,
		TabID:        sess1.TabID,
		DocumentID:   sess1.DocumentID,
		Generation:   sess1.Generation,
		SessionToken: sess1.SessionToken,
		Op:           OpStorageWrite,
		Payload:      json.RawMessage(`{"origin":"https://b.test","key":"secret","value":"pwn"}`),
	}); !errors.Is(err, ErrForgedOrigin) {
		t.Fatalf("expected ErrForgedOrigin on storage origin mismatch, got %v", err)
	}
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:      ProtocolVersion,
		TabID:        sess1.TabID,
		DocumentID:   sess1.DocumentID,
		Generation:   sess1.Generation,
		SessionToken: sess1.SessionToken,
		Op:           OpStorageRead,
		Payload:      json.RawMessage(`{"key":"https://b.test/secret"}`),
	}); !errors.Is(err, ErrForgedStorageKey) {
		t.Fatalf("expected ErrForgedStorageKey on cross-origin key prefix, got %v", err)
	}

	// 5. Permission elevation rejected
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:      ProtocolVersion,
		TabID:        sess1.TabID,
		DocumentID:   sess1.DocumentID,
		Generation:   sess1.Generation,
		SessionToken: sess1.SessionToken,
		Op:           OpPermissionRequest,
		Payload:      json.RawMessage(`{"permission":"camera"}`),
	}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}

	// 6. Reassign document on same tab (same URL!) -> old session token rejected with zero privileged ops (P09.20)
	sess2, err := b.AssignDocument("tab-1", originA, nil)
	if err != nil {
		t.Fatalf("reassign tab-1: %v", err)
	}
	if sess2.Generation != sess1.Generation+1 || sess2.SessionToken == sess1.SessionToken {
		t.Fatalf("expected incremented generation and fresh token")
	}
	if _, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:      ProtocolVersion,
		TabID:        sess1.TabID,
		DocumentID:   sess1.DocumentID,
		Generation:   sess1.Generation,
		SessionToken: sess1.SessionToken,
		Op:           OpStorageWrite,
		Payload:      json.RawMessage(`{"key":"k","value":"stale"}`),
	}); !errors.Is(err, ErrStaleSession) {
		t.Fatalf("expected ErrStaleSession for old token, got %v", err)
	}

	// Zero privileged operations executed across all rejected requests!
	if got := b.PrivilegedOpCount(); got != 0 {
		t.Fatalf("expected 0 privileged operations for rejected requests, got %d", got)
	}

	// Valid request with new session succeeds.
	resp, err := b.HandleEnvelope(context.Background(), "tab-1", Envelope{
		Version:      ProtocolVersion,
		TabID:        sess2.TabID,
		DocumentID:   sess2.DocumentID,
		Generation:   sess2.Generation,
		SessionToken: sess2.SessionToken,
		Op:           OpStorageWrite,
		Payload:      json.RawMessage(`{"key":"theme","value":"dark"}`),
	})
	if err != nil || !resp.OK {
		t.Fatalf("expected valid storage write to succeed, got resp=%+v err=%v", resp, err)
	}
	if got := b.PrivilegedOpCount(); got != 1 {
		t.Fatalf("expected 1 privileged operation, got %d", got)
	}
}

// TestResourceRouterRedirectRevalidation verifies P09.09:
// stylesheets, fonts, script modules, fetch, XHR route through the broker
// and reapply destination policy (mixed content, CSP, CORS) at every redirect hop.
func TestResourceRouterRedirectRevalidation(t *testing.T) {
	var hopCount atomic.Int32
	router := NewResourceRouter(func(ctx context.Context, method string, target *url.URL, headers http.Header) (RawNetworkResponse, error) {
		hopCount.Add(1)
		switch target.String() {
		case "https://a.test/redir-to-http.css":
			return RawNetworkResponse{
				StatusCode: http.StatusFound,
				Headers:    http.Header{"Location": {"http://a.test/insecure.css"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/redir-to-evil.js":
			return RawNetworkResponse{
				StatusCode: http.StatusFound,
				Headers:    http.Header{"Location": {"https://evil.test/pwn.js"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/redir-to-cdn.woff2":
			return RawNetworkResponse{
				StatusCode: http.StatusMovedPermanently,
				Headers:    http.Header{"Location": {"https://cdn.example.test/font.woff2"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/font.woff2":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers: http.Header{
					"Access-Control-Allow-Origin": {"https://a.test"},
					"Content-Type":                {"font/woff2"},
				},
				Body: []byte("WOFF2DATA"),
				TLS:  policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/redir-no-cors-api":
			return RawNetworkResponse{
				StatusCode: http.StatusTemporaryRedirect,
				Headers:    http.Header{"Location": {"https://cdn.example.test/private-api"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://cdn.example.test/private-api":
			return RawNetworkResponse{
				StatusCode: http.StatusOK,
				Headers:    http.Header{"Content-Type": {"application/json"}},
				Body:       []byte(`{"secret":1}`),
				TLS:        policy.TLSState{Valid: true},
			}, nil
		case "https://a.test/loop":
			return RawNetworkResponse{
				StatusCode: http.StatusFound,
				Headers:    http.Header{"Location": {"https://a.test/loop"}},
				TLS:        policy.TLSState{Valid: true},
			}, nil
		default:
			return RawNetworkResponse{StatusCode: 404, TLS: policy.TLSState{Valid: true}}, nil
		}
	})

	b := New(router)
	originA, _ := url.Parse("https://a.test/")
	csp, err := policy.ParseCSP("default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self' https://cdn.example.test; connect-src 'self' https://cdn.example.test")
	if err != nil {
		t.Fatalf("ParseCSP: %v", err)
	}
	sess, err := b.AssignDocument("tab-1", originA, csp)
	if err != nil {
		t.Fatalf("AssignDocument: %v", err)
	}

	// 1. Stylesheet redirect to HTTP blocked as active mixed content
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-to-http.css",
		Kind: policy.ResourceStyle,
	}); !errors.Is(err, policy.ErrActiveMixedContent) {
		t.Fatalf("expected ErrActiveMixedContent on css redirect to http, got %v", err)
	}

	// 2. Script module redirect to disallowed CSP origin blocked before fetching evil.test
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-to-evil.js",
		Kind: policy.ResourceScript,
	}); !errors.Is(err, policy.ErrCSPBlocked) {
		t.Fatalf("expected ErrCSPBlocked on script redirect to evil.test, got %v", err)
	}

	// 3. Font redirect to allowed CDN origin with valid ACAO succeeds
	fontResp, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-to-cdn.woff2",
		Kind: policy.ResourceFont,
	})
	if err != nil {
		t.Fatalf("expected allowed font redirect to succeed, got %v", err)
	}
	if fontResp.RedirectCount != 1 || string(fontResp.Body) != "WOFF2DATA" || fontResp.SecurityIndicator != policy.IndicatorSecure {
		t.Fatalf("unexpected font response: %+v", fontResp)
	}

	// 4. XHR/fetch redirect to cross-origin without ACAO blocked by CORS
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/redir-no-cors-api",
		Kind: policy.ResourceXHR,
	}); !errors.Is(err, policy.ErrCORSDenied) {
		t.Fatalf("expected ErrCORSDenied on XHR redirect without ACAO, got %v", err)
	}

	// 5. Redirect loop bounded by MaxRedirects
	if _, err := router.Fetch(context.Background(), sess, FetchRequest{
		URL:  "https://a.test/loop",
		Kind: policy.ResourceFetch,
	}); !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("expected ErrTooManyRedirects, got %v", err)
	}

	if hopCount.Load() == 0 {
		t.Fatal("expected transport to be invoked")
	}
	_ = strings.Contains(fontResp.FinalURL, "cdn.example.test")
}
