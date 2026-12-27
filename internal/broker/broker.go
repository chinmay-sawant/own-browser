package broker

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

// DocumentSession is the browser-assigned identity for a single living document in a tab.
type DocumentSession struct {
	TabID        string
	DocumentID   string
	Generation   uint64
	SessionToken string
	OriginURL    *url.URL
	OriginKey    string
	CSP          *policy.CSPPolicy
	Active       bool
}

// StoragePayload is the payload for OpStorageRead / OpStorageWrite.
type StoragePayload struct {
	Origin string `json:"origin,omitempty"`
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
}

// PermissionPayload is the payload for OpPermissionRequest.
type PermissionPayload struct {
	Permission policy.Permission `json:"permission"`
}

// Broker mediates all privileged browser operations on behalf of untrusted renderer children.
type Broker struct {
	mu          sync.RWMutex
	sessions    map[string]*DocumentSession // tabID -> active session
	generations map[string]uint64           // tabID -> monotonic generation
	storage     map[string]map[string]string
	permissions *policy.PermissionPolicy
	router      *ResourceRouter

	privilegedOps atomic.Int64
	activeOps     atomic.Int64
}

// New creates a new Broker with default-deny permissions and an optional ResourceRouter.
func New(router *ResourceRouter) *Broker {
	return &Broker{
		sessions:    make(map[string]*DocumentSession),
		generations: make(map[string]uint64),
		storage:     make(map[string]map[string]string),
		permissions: policy.NewPermissionPolicy(),
		router:      router,
	}
}

// AssignDocument assigns a fresh document identity, generation, and cryptographic
// session token to tabID, immediately invalidating any prior session for that tab (P09.03).
func (b *Broker) AssignDocument(tabID string, originURL *url.URL, csp *policy.CSPPolicy) (*DocumentSession, error) {
	if strings.TrimSpace(tabID) == "" {
		return nil, fmt.Errorf("%w: empty tabID", ErrMalformedEnvelope)
	}
	if originURL == nil || (originURL.Scheme != "http" && originURL.Scheme != "https") || originURL.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid origin URL", ErrInvalidURL)
	}
	token, err := randomHex(24)
	if err != nil {
		return nil, err
	}
	docID, err := randomHex(12)
	if err != nil {
		return nil, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if prev, ok := b.sessions[tabID]; ok {
		prev.Active = false
	}
	gen := b.generations[tabID] + 1
	b.generations[tabID] = gen

	uCopy := *originURL
	sess := &DocumentSession{
		TabID:        tabID,
		DocumentID:   "doc-" + docID,
		Generation:   gen,
		SessionToken: token,
		OriginURL:    &uCopy,
		OriginKey:    canonicalOriginKey(&uCopy),
		CSP:          csp,
		Active:       true,
	}
	b.sessions[tabID] = sess
	cp := *sess
	return &cp, nil
}

// RevokeTab invalidates the active session for tabID (e.g., on child crash or close).
func (b *Broker) RevokeTab(tabID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sess, ok := b.sessions[tabID]; ok {
		sess.Active = false
		delete(b.sessions, tabID)
	}
}

// ActiveSession returns a copy of the active session for tabID, if any.
func (b *Broker) ActiveSession(tabID string) (*DocumentSession, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	sess, ok := b.sessions[tabID]
	if !ok || !sess.Active {
		return nil, false
	}
	cp := *sess
	return &cp, true
}

// PrivilegedOpCount returns the total number of privileged operations executed by the broker.
func (b *Broker) PrivilegedOpCount() int64 {
	return b.privilegedOps.Load()
}

// ActiveOpCount returns the number of currently in-flight stream operations.
func (b *Broker) ActiveOpCount() int64 {
	return b.activeOps.Load()
}

// HandleEnvelope validates the sender's tab binding, session token, generation,
// and origin before performing any privileged work (P09.02, P09.03, P09.20).
func (b *Broker) HandleEnvelope(ctx context.Context, connTabID string, env Envelope) (Response, error) {
	resp := Response{
		Version:   ProtocolVersion,
		RequestID: env.RequestID,
	}
	if env.Version != ProtocolVersion {
		resp.Error = ErrUnsupportedVersion.Error()
		return resp, ErrUnsupportedVersion
	}
	if env.TabID != connTabID {
		resp.Error = ErrCrossTabMessage.Error()
		return resp, fmt.Errorf("%w: envelope tab %q on connection for %q", ErrCrossTabMessage, env.TabID, connTabID)
	}

	b.mu.RLock()
	sess, ok := b.sessions[connTabID]
	var activeSess DocumentSession
	if ok && sess.Active {
		activeSess = *sess
	} else {
		ok = false
	}
	b.mu.RUnlock()

	if !ok ||
		env.DocumentID != activeSess.DocumentID ||
		env.Generation != activeSess.Generation ||
		subtle.ConstantTimeCompare([]byte(env.SessionToken), []byte(activeSess.SessionToken)) != 1 {
		resp.Error = ErrStaleSession.Error()
		return resp, ErrStaleSession
	}

	if env.ClaimedOrigin != "" && !strings.EqualFold(strings.TrimSpace(env.ClaimedOrigin), activeSess.OriginKey) {
		resp.Error = ErrForgedOrigin.Error()
		return resp, fmt.Errorf("%w: claimed %q want %q", ErrForgedOrigin, env.ClaimedOrigin, activeSess.OriginKey)
	}

	switch env.Op {
	case OpStorageRead:
		var p StoragePayload
		if err := strictUnmarshal(env.Payload, &p); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		if err := validateStorageScope(&activeSess, p); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		b.privilegedOps.Add(1)
		b.mu.RLock()
		val := b.storage[activeSess.OriginKey][p.Key]
		b.mu.RUnlock()
		out, _ := json.Marshal(map[string]string{"value": val})
		resp.OK = true
		resp.Payload = out
		return resp, nil

	case OpStorageWrite:
		var p StoragePayload
		if err := strictUnmarshal(env.Payload, &p); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		if err := validateStorageScope(&activeSess, p); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		b.privilegedOps.Add(1)
		b.mu.Lock()
		if b.storage[activeSess.OriginKey] == nil {
			b.storage[activeSess.OriginKey] = make(map[string]string)
		}
		b.storage[activeSess.OriginKey][p.Key] = p.Value
		b.mu.Unlock()
		resp.OK = true
		return resp, nil

	case OpPermissionRequest:
		var p PermissionPayload
		if err := strictUnmarshal(env.Payload, &p); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		if b.permissions.Check(activeSess.OriginURL, p.Permission) != policy.PermissionGranted {
			resp.Error = ErrPermissionDenied.Error()
			return resp, fmt.Errorf("%w: %s", ErrPermissionDenied, p.Permission)
		}
		b.privilegedOps.Add(1)
		resp.OK = true
		return resp, nil

	case OpFetchResource:
		if b.router == nil {
			resp.Error = "resource router not configured"
			return resp, errors.New("broker: resource router not configured")
		}
		var req FetchRequest
		if err := strictUnmarshal(env.Payload, &req); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		b.privilegedOps.Add(1)
		res, err := b.router.Fetch(ctx, &activeSess, req)
		if err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		out, _ := json.Marshal(res)
		resp.OK = true
		resp.Payload = out
		return resp, nil

	case OpDOMMutation:
		var m DOMMutation
		if err := strictUnmarshal(env.Payload, &m); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		if err := ValidateDOMMutation(m); err != nil {
			resp.Error = err.Error()
			return resp, err
		}
		b.privilegedOps.Add(1)
		resp.OK = true
		return resp, nil

	case OpLog:
		b.privilegedOps.Add(1)
		resp.OK = true
		return resp, nil

	default:
		resp.Error = ErrUnknownOp.Error()
		return resp, ErrUnknownOp
	}
}

// HandleControlStream processes framed control messages from a renderer pipe.
// On a truncated message or framing error, it cancels and waits for all pending
// operations before returning (P09.19).
func (b *Broker) HandleControlStream(ctx context.Context, connTabID string, r io.Reader, w io.Writer) error {
	streamCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var writeMu sync.Mutex

	defer func() {
		cancel()
		wg.Wait()
	}()

	for {
		raw, err := ReadControl(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			// Truncated or oversized frame: cancel all pending ops and dispose stream.
			cancel()
			wg.Wait()
			return err
		}

		env, err := DecodeEnvelope(raw)
		if err != nil {
			cancel()
			wg.Wait()
			return err
		}

		b.activeOps.Add(1)
		wg.Add(1)
		go func(e Envelope) {
			defer wg.Done()
			defer b.activeOps.Add(-1)

			resp, _ := b.HandleEnvelope(streamCtx, connTabID, e)
			if w == nil || streamCtx.Err() != nil {
				return
			}
			out, merr := json.Marshal(resp)
			if merr != nil {
				return
			}
			writeMu.Lock()
			_ = WriteControl(w, out)
			writeMu.Unlock()
		}(env)
	}
}

func validateStorageScope(sess *DocumentSession, p StoragePayload) error {
	if p.Origin != "" && !strings.EqualFold(strings.TrimSpace(p.Origin), sess.OriginKey) {
		return fmt.Errorf("%w: storage origin %q != %q", ErrForgedOrigin, p.Origin, sess.OriginKey)
	}
	if strings.TrimSpace(p.Key) == "" || len(p.Key) > 512 {
		return fmt.Errorf("%w: invalid storage key", ErrForgedStorageKey)
	}
	// Reject keys attempting to reference another origin namespace (e.g. "https://other.test/...")
	if strings.Contains(p.Key, "://") && !strings.HasPrefix(strings.ToLower(p.Key), strings.ToLower(sess.OriginKey)) {
		return fmt.Errorf("%w: cross-origin key prefix %q", ErrForgedStorageKey, p.Key)
	}
	return nil
}

func strictUnmarshal(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: empty payload", ErrMalformedEnvelope)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ErrMalformedEnvelope, err)
	}
	return nil
}

func canonicalOriginKey(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") || port == "" {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("broker: generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
