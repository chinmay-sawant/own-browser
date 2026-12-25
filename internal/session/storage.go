package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

const (
	// DefaultStorageQuota is the default per-origin byte budget for localStorage and sessionStorage.
	DefaultStorageQuota = 1 << 20 // 1 MiB
	storageSnapshotFile = "storage.json"
)

// ErrQuotaExceeded is returned when a storage write would exceed the origin's byte quota.
var ErrQuotaExceeded = errors.New("storage quota exceeded")

// StorageStore manages bounded localStorage (keyed by policy.PersistentKey) and
// sessionStorage (keyed by policy.SessionKey). Distinct key types ensure a session
// key cannot be passed to a persistent map at compile time.
type StorageStore struct {
	mu        sync.Mutex
	dir       string
	ephemeral bool
	quota     int
	writeHook func(tmpPath string) error

	local   map[policy.PersistentKey]map[string]string
	session map[policy.SessionKey]map[string]string
}

type storageDiskSnapshot struct {
	Entries []storageDiskOrigin `json:"entries"`
}

type storageDiskOrigin struct {
	Profile uint64            `json:"profile"`
	Origin  string            `json:"origin"`
	Items   map[string]string `json:"items"`
}

// NewStorageStore initializes a storage store. When ephemeral is false and dir is non-empty,
// any previously committed storage snapshot in dir is loaded.
func NewStorageStore(dir string, ephemeral bool, quota int, writeHook func(tmpPath string) error) (*StorageStore, error) {
	if quota <= 0 {
		quota = DefaultStorageQuota
	}
	s := &StorageStore{
		dir:       dir,
		ephemeral: ephemeral,
		quota:     quota,
		writeHook: writeHook,
		local:     make(map[policy.PersistentKey]map[string]string),
		session:   make(map[policy.SessionKey]map[string]string),
	}
	if !ephemeral && dir != "" {
		if err := s.loadLocalFromDisk(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// SetWriteHook installs or clears an optional hook invoked before atomic rename,
// used to test write-failure rollback and temp-file cleanup.
func (s *StorageStore) SetWriteHook(hook func(tmpPath string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeHook = hook
}

func (s *StorageStore) GetLocal(key policy.PersistentKey, k string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.local[key][k]
	return v, ok
}

func (s *StorageStore) SetLocal(key policy.PersistentKey, k, v string) error {
	if key.IsZero() {
		return policy.ErrOpaqueOrigin
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.local[key]
	if err := checkQuota(bucket, k, v, s.quota); err != nil {
		return err
	}

	prevVal, hadPrev := "", false
	hadBucket := bucket != nil
	if hadBucket {
		prevVal, hadPrev = bucket[k]
	} else {
		bucket = make(map[string]string)
		s.local[key] = bucket
	}
	bucket[k] = v

	if !s.ephemeral && s.dir != "" {
		if err := s.persistLocalLocked(); err != nil {
			// Roll back in-memory state so previous committed value remains intact.
			if hadPrev {
				bucket[k] = prevVal
			} else {
				delete(bucket, k)
				if !hadBucket && len(bucket) == 0 {
					delete(s.local, key)
				}
			}
			return err
		}
	}
	return nil
}

func (s *StorageStore) RemoveLocal(key policy.PersistentKey, k string) error {
	if key.IsZero() {
		return policy.ErrOpaqueOrigin
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.local[key]
	if bucket == nil {
		return nil
	}
	prevVal, existed := bucket[k]
	if !existed {
		return nil
	}
	delete(bucket, k)
	if len(bucket) == 0 {
		delete(s.local, key)
	}
	if !s.ephemeral && s.dir != "" {
		if err := s.persistLocalLocked(); err != nil {
			if s.local[key] == nil {
				s.local[key] = bucket
			}
			bucket[k] = prevVal
			return err
		}
	}
	return nil
}

func (s *StorageStore) ClearLocal(key policy.PersistentKey) error {
	if key.IsZero() {
		return policy.ErrOpaqueOrigin
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed := s.local[key]
	if !existed {
		return nil
	}
	delete(s.local, key)
	if !s.ephemeral && s.dir != "" {
		if err := s.persistLocalLocked(); err != nil {
			s.local[key] = prev
			return err
		}
	}
	return nil
}

func (s *StorageStore) LocalKeys(key policy.PersistentKey) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sortedKeys(s.local[key])
}

func (s *StorageStore) GetSession(key policy.SessionKey, k string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.session[key][k]
	return v, ok
}

func (s *StorageStore) SetSession(key policy.SessionKey, k, v string) error {
	if key.IsZero() {
		return policy.ErrOpaqueOrigin
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.session[key]
	if err := checkQuota(bucket, k, v, s.quota); err != nil {
		return err
	}
	if bucket == nil {
		bucket = make(map[string]string)
		s.session[key] = bucket
	}
	bucket[k] = v
	return nil
}

func (s *StorageStore) RemoveSession(key policy.SessionKey, k string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if bucket := s.session[key]; bucket != nil {
		delete(bucket, k)
		if len(bucket) == 0 {
			delete(s.session, key)
		}
	}
}

func (s *StorageStore) ClearSession(key policy.SessionKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.session, key)
}

func (s *StorageStore) SessionKeys(key policy.SessionKey) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sortedKeys(s.session[key])
}

// ClearSessionTab removes all sessionStorage buckets owned by the given (profile, tab).
func (s *StorageStore) ClearSessionTab(profile, tab uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.session {
		if k.Profile() == profile && k.Tab() == tab {
			delete(s.session, k)
		}
	}
}

// ClearSessionOrigin removes all sessionStorage buckets for a profile and origin across all tabs.
func (s *StorageStore) ClearSessionOrigin(owner policy.PersistentKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.session {
		if k.Owner() == owner {
			delete(s.session, k)
		}
	}
}

// ClearAllMemory wipes all in-memory localStorage and sessionStorage (used on ephemeral close).
func (s *StorageStore) ClearAllMemory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.local)
	clear(s.session)
}

func (s *StorageStore) loadLocalFromDisk() error {
	path := filepath.Join(s.dir, storageSnapshotFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap storageDiskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	for _, entry := range snap.Entries {
		o, err := policy.ParseOrigin(entry.Origin)
		if err != nil {
			continue
		}
		pk, err := policy.NewPersistentKey(entry.Profile, o)
		if err != nil {
			continue
		}
		if len(entry.Items) == 0 {
			continue
		}
		cp := make(map[string]string, len(entry.Items))
		for k, v := range entry.Items {
			cp[k] = v
		}
		s.local[pk] = cp
	}
	return nil
}

func (s *StorageStore) persistLocalLocked() error {
	snap := storageDiskSnapshot{Entries: make([]storageDiskOrigin, 0, len(s.local))}
	for pk, items := range s.local {
		if len(items) == 0 {
			continue
		}
		cp := make(map[string]string, len(items))
		for k, v := range items {
			cp[k] = v
		}
		snap.Entries = append(snap.Entries, storageDiskOrigin{
			Profile: pk.Profile(),
			Origin:  pk.Origin().String(),
			Items:   cp,
		})
	}
	sort.Slice(snap.Entries, func(i, j int) bool {
		if snap.Entries[i].Profile != snap.Entries[j].Profile {
			return snap.Entries[i].Profile < snap.Entries[j].Profile
		}
		return snap.Entries[i].Origin < snap.Entries[j].Origin
	})
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(s.dir, storageSnapshotFile), data, s.writeHook)
}

func checkQuota(bucket map[string]string, k, v string, quota int) error {
	total := 0
	for ek, ev := range bucket {
		if ek == k {
			continue
		}
		total += len(ek) + len(ev)
	}
	total += len(k) + len(v)
	if total > quota {
		return ErrQuotaExceeded
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// atomicWriteFile writes data to a temporary file in the target directory,
// fsyncs it, runs an optional failure-injection hook, and atomically renames it
// over targetPath. On any error, the temporary file is removed so no orphaned
// temp files remain and the previous committed file stays intact.
func atomicWriteFile(targetPath string, data []byte, hook func(tmpPath string) error) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(targetPath)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if hook != nil {
		if err := hook(tmpPath); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
