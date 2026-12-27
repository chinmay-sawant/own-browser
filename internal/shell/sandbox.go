package shell

import (
	"context"
	"fmt"
	"net/url"
	"sync"

	"github.com/chinmay-sawant/own-browser/internal/broker"
	"github.com/chinmay-sawant/own-browser/internal/isolation"
	"github.com/chinmay-sawant/own-browser/internal/policy"
	"github.com/chinmay-sawant/own-browser/internal/renderer"
)

func tabKey(id uint64) string {
	return fmt.Sprintf("tab-%d", id)
}

func defaultTabSandboxConfig() isolation.SandboxConfig {
	return isolation.SandboxConfig{
		MemoryBytes:     512 << 20,
		MaxOpenFiles:    64,
		WatchdogTimeout: 0,
	}
}

type tabSandbox struct {
	mu         sync.RWMutex
	broker     *broker.Broker
	router     *broker.ResourceRouter
	supervisor *isolation.Supervisor
	cfg        isolation.SandboxConfig
	tabs       map[uint64]*isolation.ManagedTab
}

func newTabSandbox(factory isolation.CommandFactory, router *broker.ResourceRouter, cfg isolation.SandboxConfig) *tabSandbox {
	if factory == nil {
		factory = renderer.CommandFactory()
	}
	b := broker.New(router)
	return &tabSandbox{
		broker:     b,
		router:     router,
		supervisor: isolation.NewSupervisor(b, factory),
		cfg:        cfg,
		tabs:       make(map[uint64]*isolation.ManagedTab),
	}
}

func sanitizeSandboxOrigin(origin *url.URL) *url.URL {
	if origin != nil && (origin.Scheme == "http" || origin.Scheme == "https") && origin.Hostname() != "" {
		return origin
	}
	u, _ := url.Parse("https://opaque.invalid/")
	return u
}

func sameSandboxOrigin(a, b *url.URL) bool {
	oa, errA := policy.OriginFromURL(a)
	ob, errB := policy.OriginFromURL(b)
	if errA != nil || errB != nil {
		return false
	}
	return oa == ob
}

func (s *tabSandbox) ensureTab(ctx context.Context, tabID uint64, origin *url.URL, csp *policy.CSPPolicy) (*isolation.ManagedTab, error) {
	cleanOrigin := sanitizeSandboxOrigin(origin)

	s.mu.RLock()
	existing := s.tabs[tabID]
	s.mu.RUnlock()

	if existing != nil {
		state, _, sess, _ := existing.Snapshot()
		if state == isolation.TabStateRunning && sess != nil && sameSandboxOrigin(sess.OriginURL, cleanOrigin) && sess.CSP == csp {
			return existing, nil
		}
	}

	mt, err := s.supervisor.LaunchTab(ctx, tabKey(tabID), cleanOrigin, csp, s.cfg)
	if mt != nil {
		s.mu.Lock()
		s.tabs[tabID] = mt
		s.mu.Unlock()
	}
	return mt, err
}

func (s *tabSandbox) retryTab(ctx context.Context, tabID uint64, origin *url.URL, csp *policy.CSPPolicy) (*isolation.ManagedTab, error) {
	cleanOrigin := sanitizeSandboxOrigin(origin)
	mt, err := s.supervisor.RetryTab(ctx, tabKey(tabID), cleanOrigin, csp, s.cfg)
	if mt != nil {
		s.mu.Lock()
		s.tabs[tabID] = mt
		s.mu.Unlock()
	}
	return mt, err
}

func (s *tabSandbox) closeTab(tabID uint64) {
	s.mu.Lock()
	delete(s.tabs, tabID)
	s.mu.Unlock()
	s.supervisor.CloseTab(tabKey(tabID))
}

func (s *tabSandbox) closeAll(tabIDs []uint64) {
	seen := make(map[uint64]struct{}, len(tabIDs))
	for _, id := range tabIDs {
		seen[id] = struct{}{}
		s.closeTab(id)
	}

	s.mu.RLock()
	var remaining []uint64
	for id := range s.tabs {
		if _, ok := seen[id]; !ok {
			remaining = append(remaining, id)
		}
	}
	s.mu.RUnlock()

	for _, id := range remaining {
		s.closeTab(id)
	}
}

func (s *tabSandbox) tabState(tabID uint64) (isolation.TabState, string, int) {
	s.mu.RLock()
	mt := s.tabs[tabID]
	s.mu.RUnlock()
	if mt == nil {
		return isolation.TabStateIdle, "", 0
	}
	state, reason, _, pid := mt.Snapshot()
	return state, reason, pid
}

func (s *tabSandbox) managedTab(tabID uint64) *isolation.ManagedTab {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tabs[tabID]
}

func (s *tabSandbox) activeSession(tabID uint64) (*broker.DocumentSession, *broker.ResourceRouter, bool) {
	if s == nil || s.router == nil {
		return nil, nil, false
	}
	s.mu.RLock()
	mt := s.tabs[tabID]
	s.mu.RUnlock()
	if mt == nil {
		return nil, nil, false
	}
	state, _, sess, _ := mt.Snapshot()
	if state != isolation.TabStateRunning || sess == nil || !sess.Active {
		return nil, nil, false
	}
	return sess, s.router, true
}
