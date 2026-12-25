// Package script embeds the Ekuma JavaScript engine and binds it to the
// document DOM tree and event loop behind an explicit trust boundary.
package script

import (
	"errors"
	"sync/atomic"
)

var (
	// ErrUntrustedScript is returned when script execution is requested without
	// a trusted capability issued by an authorized loader.
	ErrUntrustedScript = errors.New("script: untrusted document capability")

	// ErrDisposed is returned when an operation is attempted on a disposed or
	// cancelled Runtime whose VM has been discarded.
	ErrDisposed = errors.New("script: runtime is disposed")
)

// TrustedCapability authorizes a document to create and run a JavaScript VM.
// The unexported field prevents callers outside trusted loaders from forging
// a valid capability; the zero value is always untrusted.
type TrustedCapability struct {
	trusted bool
}

// Trusted reports whether this capability authorizes script execution.
func (c TrustedCapability) Trusted() bool {
	return c.trusted
}

// IssueEmbeddedCapability issues a TrustedCapability for embedded trusted
// fixture documents.
func IssueEmbeddedCapability() TrustedCapability {
	return TrustedCapability{trusted: true}
}

// TrustPolicy tracks script VM creations across documents so callers and tests
// can verify that untrusted (network or redirected) documents never allocate a VM.
type TrustPolicy struct {
	vmCreations atomic.Uint64
}

// NewTrustPolicy constructs a TrustPolicy with a zero VM creation counter.
func NewTrustPolicy() *TrustPolicy {
	return &TrustPolicy{}
}

// VMCreations returns the total number of ekuma.VM instances created under
// this policy. Safe for concurrent use.
func (p *TrustPolicy) VMCreations() uint64 {
	if p == nil {
		return 0
	}
	return p.vmCreations.Load()
}

func (p *TrustPolicy) recordVMCreation() {
	if p != nil {
		p.vmCreations.Add(1)
	}
}
