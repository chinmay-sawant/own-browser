package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

const bookmarksSnapshotFile = "bookmarks.json"

// ErrInvalidBookmarkURL is returned when a bookmark URL is not a valid http/https address.
var ErrInvalidBookmarkURL = errors.New("invalid bookmark URL")

// Bookmark is a persisted user bookmark with safe plain-text display title
// and credential-free URL.
type Bookmark struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// SanitizeBookmarkURL validates that raw is an http or https URL and strips any
// embedded userinfo (username/password credentials).
func SanitizeBookmarkURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return "", ErrInvalidBookmarkURL
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return "", ErrInvalidBookmarkURL
	}
	u.Scheme = scheme
	u.User = nil // Never persist credentials in bookmarks.
	return u.String(), nil
}

// SanitizeBookmarkTitle strips control characters, collapses whitespace, and
// caps length so bookmark labels remain safe plain display text.
func SanitizeBookmarkTitle(raw, fallbackURL string) string {
	var b strings.Builder
	prevSpace := true
	runes := 0
	for _, r := range raw {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
				runes++
			}
			continue
		}
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		prevSpace = false
		runes++
		if runes >= 128 {
			break
		}
	}
	title := strings.TrimSpace(b.String())
	if title != "" {
		return title
	}
	if u, err := url.Parse(fallbackURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "Bookmark"
}

// BookmarkStore persists explicit user bookmarks atomically to disk when durable,
// or keeps them strictly in memory when ephemeral.
type BookmarkStore struct {
	mu        sync.Mutex
	dir       string
	ephemeral bool
	nextID    uint64
	items     []Bookmark
	writeHook func(tmpPath string) error
}

type bookmarkDiskSnapshot struct {
	NextID uint64     `json:"next_id"`
	Items  []Bookmark `json:"items"`
}

func NewBookmarkStore(dir string, ephemeral bool, writeHook func(tmpPath string) error) (*BookmarkStore, error) {
	b := &BookmarkStore{
		dir:       dir,
		ephemeral: ephemeral,
		writeHook: writeHook,
	}
	if !ephemeral && dir != "" {
		if err := b.loadFromDisk(); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (b *BookmarkStore) Add(title, rawURL string) (Bookmark, error) {
	cleanURL, err := SanitizeBookmarkURL(rawURL)
	if err != nil {
		return Bookmark{}, err
	}
	cleanTitle := SanitizeBookmarkTitle(title, cleanURL)

	b.mu.Lock()
	defer b.mu.Unlock()

	prevNext := b.nextID
	b.nextID++
	bm := Bookmark{
		ID:    fmt.Sprintf("bm-%d", b.nextID),
		Title: cleanTitle,
		URL:   cleanURL,
	}
	b.items = append(b.items, bm)
	if !b.ephemeral && b.dir != "" {
		if err := b.persistLocked(); err != nil {
			b.items = b.items[:len(b.items)-1]
			b.nextID = prevNext
			return Bookmark{}, err
		}
	}
	return bm, nil
}

func (b *BookmarkStore) Delete(id string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	idx := -1
	for i, item := range b.items {
		if item.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	removed := b.items[idx]
	b.items = append(b.items[:idx], b.items[idx+1:]...)
	if !b.ephemeral && b.dir != "" {
		if err := b.persistLocked(); err != nil {
			// Restore on write failure.
			b.items = append(b.items[:idx], append([]Bookmark{removed}, b.items[idx:]...)...)
			return false, err
		}
	}
	return true, nil
}

func (b *BookmarkStore) List() []Bookmark {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Bookmark, len(b.items))
	copy(out, b.items)
	return out
}

func (b *BookmarkStore) ClearMemory() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.items = nil
}

func (b *BookmarkStore) loadFromDisk() error {
	path := filepath.Join(b.dir, bookmarksSnapshotFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap bookmarkDiskSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	b.nextID = snap.NextID
	b.items = make([]Bookmark, 0, len(snap.Items))
	for _, item := range snap.Items {
		cleanURL, err := SanitizeBookmarkURL(item.URL)
		if err != nil {
			continue
		}
		b.items = append(b.items, Bookmark{
			ID:    item.ID,
			Title: SanitizeBookmarkTitle(item.Title, cleanURL),
			URL:   cleanURL,
		})
	}
	return nil
}

func (b *BookmarkStore) persistLocked() error {
	snap := bookmarkDiskSnapshot{
		NextID: b.nextID,
		Items:  b.items,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(b.dir, bookmarksSnapshotFile), data, b.writeHook)
}
