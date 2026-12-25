package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/chinmay-sawant/own-browser/internal/policy"
)

const cookiesSnapshotFile = "cookies.json"

// ProfileConfig configures a durable or ephemeral browser profile.
type ProfileConfig struct {
	ID           uint64
	Dir          string
	Ephemeral    bool
	StorageQuota int
	WriteHook    func(tmpPath string) error
}

// Profile owns all browser-level session state for one user profile:
// localStorage, sessionStorage, cookies, and bookmarks.
type Profile struct {
	ID        uint64
	Dir       string
	Ephemeral bool
	Storage   *StorageStore
	Cookies   *CookieJar
	Bookmarks *BookmarkStore
	writeHook func(tmpPath string) error
}

// OpenProfile opens a durable or ephemeral profile.
// In ephemeral mode, no files are read from or written to Dir.
func OpenProfile(cfg ProfileConfig) (*Profile, error) {
	if cfg.ID == 0 {
		cfg.ID = 1
	}
	storage, err := NewStorageStore(cfg.Dir, cfg.Ephemeral, cfg.StorageQuota, cfg.WriteHook)
	if err != nil {
		return nil, err
	}
	bookmarks, err := NewBookmarkStore(cfg.Dir, cfg.Ephemeral, cfg.WriteHook)
	if err != nil {
		return nil, err
	}
	jar := NewCookieJar()
	p := &Profile{
		ID:        cfg.ID,
		Dir:       cfg.Dir,
		Ephemeral: cfg.Ephemeral,
		Storage:   storage,
		Cookies:   jar,
		Bookmarks: bookmarks,
		writeHook: cfg.WriteHook,
	}
	if !cfg.Ephemeral && cfg.Dir != "" {
		if err := p.loadCookies(); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// PersistentKey builds a PersistentKey for this profile and origin.
func (p *Profile) PersistentKey(origin policy.Origin) (policy.PersistentKey, error) {
	return policy.NewPersistentKey(p.ID, origin)
}

// SessionKey builds a SessionKey for this profile, tab, and origin.
func (p *Profile) SessionKey(tab uint64, origin policy.Origin) (policy.SessionKey, error) {
	return policy.NewSessionKey(p.ID, tab, origin)
}

// ClearSiteData clears localStorage, sessionStorage, cookies, and (via callback)
// HTTP cache entries for the selected origin only, leaving other origins untouched.
func (p *Profile) ClearSiteData(origin policy.Origin, clearCache func(policy.PersistentKey)) error {
	pk, err := p.PersistentKey(origin)
	if err != nil {
		return err
	}
	if err := p.Storage.ClearLocal(pk); err != nil {
		return err
	}
	p.Storage.ClearSessionOrigin(pk)
	p.Cookies.ClearOrigin(origin)
	if !p.Ephemeral && p.Dir != "" {
		if err := p.SaveCookies(time.Now()); err != nil {
			return err
		}
	}
	if clearCache != nil {
		clearCache(pk)
	}
	return nil
}

// SaveCookies atomically persists non-expired persistent cookies (never session cookies).
func (p *Profile) SaveCookies(now time.Time) error {
	if p.Ephemeral || p.Dir == "" {
		return nil
	}
	snap := p.Cookies.PersistentSnapshot(now)
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(p.Dir, cookiesSnapshotFile), data, p.writeHook)
}

func (p *Profile) loadCookies() error {
	path := filepath.Join(p.Dir, cookiesSnapshotFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap []StoredCookie
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	p.Cookies.LoadSnapshot(snap, time.Now())
	return nil
}

// Close flushes persistent cookies for durable profiles, or wipes all in-memory
// state without touching disk for ephemeral profiles.
func (p *Profile) Close() error {
	if p.Ephemeral {
		p.Storage.ClearAllMemory()
		p.Cookies.ClearAll()
		p.Bookmarks.ClearMemory()
		return nil
	}
	return p.SaveCookies(time.Now())
}
