package broker

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

const (
	// ProtocolVersion is the current narrow browser<->renderer IPC protocol version.
	ProtocolVersion uint16 = 1

	// MaxControlSize is the hard upper bound (64 KiB) for a single control message.
	MaxControlSize = 64 << 10

	// MaxMutationNodes bounds a single DOM mutation batch from an untrusted child.
	MaxMutationNodes = 256
	// MaxMutationValueLen bounds attribute or text values in a DOM mutation.
	MaxMutationValueLen = 4096
)

// OpCode identifies an operation in the narrow broker protocol.
type OpCode string

const (
	OpFetchResource     OpCode = "fetch_resource"
	OpStorageRead       OpCode = "storage_read"
	OpStorageWrite      OpCode = "storage_write"
	OpPermissionRequest OpCode = "permission_request"
	OpDOMMutation       OpCode = "dom_mutation"
	OpLog               OpCode = "log"
)

var (
	ErrInvalidControlSize = errors.New("broker: invalid control message size")
	ErrTruncatedMessage   = errors.New("broker: truncated control message")
	ErrMalformedEnvelope  = errors.New("broker: malformed IPC envelope")
	ErrUnsupportedVersion = errors.New("broker: unsupported protocol version")
	ErrUnknownOp          = errors.New("broker: unknown operation")
	ErrCrossTabMessage    = errors.New("broker: cross-tab message rejected")
	ErrStaleSession       = errors.New("broker: stale or revoked document session")
	ErrForgedOrigin       = errors.New("broker: renderer claimed mismatched origin")
	ErrForgedStorageKey   = errors.New("broker: renderer claimed unauthorized storage key")
	ErrPermissionDenied   = errors.New("broker: permission denied by browser policy")
	ErrInvalidMutation    = errors.New("broker: invalid DOM mutation")
	ErrInvalidURL         = errors.New("broker: invalid URL")
)

// Envelope is the versioned control message sent between a renderer child and the broker.
type Envelope struct {
	Version       uint16          `json:"version"`
	RequestID     uint64          `json:"request_id"`
	TabID         string          `json:"tab_id"`
	DocumentID    string          `json:"document_id"`
	Generation    uint64          `json:"generation"`
	SessionToken  string          `json:"session_token"`
	Op            OpCode          `json:"op"`
	ClaimedOrigin string          `json:"claimed_origin,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// Response is the broker's reply to a control envelope.
type Response struct {
	Version   uint16          `json:"version"`
	RequestID uint64          `json:"request_id"`
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// ReadControl reads a single length-prefixed control message from r.
// Declarations of 0 or >65536 bytes are rejected before allocating or reading any body bytes.
func ReadControl(r io.Reader) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: prefix: %v", ErrTruncatedMessage, err)
		}
		return nil, fmt.Errorf("read control size: %w", err)
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > MaxControlSize {
		return nil, fmt.Errorf("%w: %d (allowed 1..%d)", ErrInvalidControlSize, n, MaxControlSize)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: expected %d bytes: %v", ErrTruncatedMessage, n, err)
		}
		return nil, fmt.Errorf("read control body: %w", err)
	}
	return body, nil
}

// WriteControl writes a single length-prefixed control message to w.
func WriteControl(w io.Writer, body []byte) error {
	if len(body) == 0 || len(body) > MaxControlSize {
		return fmt.Errorf("%w: %d", ErrInvalidControlSize, len(body))
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(body)))
	if _, err := w.Write(prefix[:]); err != nil {
		return fmt.Errorf("write control size: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("write control body: %w", err)
	}
	return nil
}

// EncodeEnvelope serializes env into bounded JSON bytes.
func EncodeEnvelope(env Envelope) ([]byte, error) {
	data, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformedEnvelope, err)
	}
	if len(data) == 0 || len(data) > MaxControlSize {
		return nil, fmt.Errorf("%w: encoded size %d", ErrInvalidControlSize, len(data))
	}
	return data, nil
}

// DecodeEnvelope decodes and validates the structure of a control envelope.
func DecodeEnvelope(raw []byte) (Envelope, error) {
	if len(raw) == 0 || len(raw) > MaxControlSize {
		return Envelope{}, fmt.Errorf("%w: %d", ErrInvalidControlSize, len(raw))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var env Envelope
	if err := dec.Decode(&env); err != nil {
		return Envelope{}, fmt.Errorf("%w: %v", ErrMalformedEnvelope, err)
	}
	// Reject trailing garbage after the JSON object.
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return Envelope{}, fmt.Errorf("%w: trailing data", ErrMalformedEnvelope)
	}
	if env.Version != ProtocolVersion {
		return Envelope{}, fmt.Errorf("%w: got %d want %d", ErrUnsupportedVersion, env.Version, ProtocolVersion)
	}
	if strings.TrimSpace(env.TabID) == "" || strings.TrimSpace(env.DocumentID) == "" || strings.TrimSpace(env.SessionToken) == "" {
		return Envelope{}, fmt.Errorf("%w: missing tab_id, document_id, or session_token", ErrMalformedEnvelope)
	}
	switch env.Op {
	case OpFetchResource, OpStorageRead, OpStorageWrite, OpPermissionRequest, OpDOMMutation, OpLog:
	default:
		return Envelope{}, fmt.Errorf("%w: %q", ErrUnknownOp, env.Op)
	}
	return env, nil
}

// DOMMutation represents a bounded mutation request from a renderer child.
type DOMMutation struct {
	TargetNodeID uint64 `json:"target_node_id"`
	Kind         string `json:"kind"` // "set_text", "set_attr", "remove_attr"
	Name         string `json:"name,omitempty"`
	Value        string `json:"value,omitempty"`
}

// ValidateDOMMutation checks a renderer DOM mutation against structural and security bounds.
func ValidateDOMMutation(m DOMMutation) error {
	if m.TargetNodeID == 0 {
		return fmt.Errorf("%w: target_node_id must be non-zero", ErrInvalidMutation)
	}
	if len(m.Value) > MaxMutationValueLen || strings.ContainsRune(m.Value, '\x00') {
		return fmt.Errorf("%w: invalid value length or NUL byte", ErrInvalidMutation)
	}
	switch m.Kind {
	case "set_text":
		return nil
	case "set_attr", "remove_attr":
		name := strings.ToLower(strings.TrimSpace(m.Name))
		if name == "" || len(name) > 128 || strings.ContainsAny(name, " \t\r\n<>\"'=/\x00") {
			return fmt.Errorf("%w: invalid attribute name %q", ErrInvalidMutation, m.Name)
		}
		if strings.HasPrefix(name, "on") {
			return fmt.Errorf("%w: inline event handler attribute %q rejected", ErrInvalidMutation, name)
		}
		if name == "srcdoc" {
			return fmt.Errorf("%w: srcdoc attribute rejected", ErrInvalidMutation)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported mutation kind %q", ErrInvalidMutation, m.Kind)
	}
}

// ValidateURL parses and checks an untrusted URL string for control characters and allowed schemes.
func ValidateURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > 8192 {
		return nil, fmt.Errorf("%w: empty or oversized", ErrInvalidURL)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return nil, fmt.Errorf("%w: control character", ErrInvalidURL)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
		if u.Hostname() == "" {
			return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
		}
		return u, nil
	default:
		return nil, fmt.Errorf("%w: disallowed scheme %q", ErrInvalidURL, scheme)
	}
}

// ParseFragment safely parses and normalizes a URL fragment identifier without panicking or leaking control chars.
func ParseFragment(raw string) (string, error) {
	if len(raw) > 4096 {
		return "", fmt.Errorf("%w: fragment too long", ErrInvalidURL)
	}
	raw = strings.TrimPrefix(raw, "#")
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: control char in fragment", ErrInvalidURL)
		}
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", fmt.Errorf("%w: bad percent-encoding: %v", ErrInvalidURL, err)
	}
	for _, r := range decoded {
		if r == 0 {
			return "", fmt.Errorf("%w: NUL byte in decoded fragment", ErrInvalidURL)
		}
	}
	return decoded, nil
}
