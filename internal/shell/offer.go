package shell

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/chinmay-sawant/own-browser/internal/resource"
	"github.com/chinmay-sawant/ownframe"
)

// offer is a question shown in the header. Page content cannot draw over the
// header or name its actions, so only the user can accept one.
type offer struct {
	text, yes string
	accept    func(context.Context)
}

// offerDownload asks before saving. tab is the one whose load turned out to be
// a file; a tab that was opened only for it is closed again.
func (h *browserHost) offerDownload(ctx context.Context, tab *Tab, d *resource.Download) {
	tab.history.Stop()
	if current, ok := tab.history.Current(); ok {
		tab.addressText = current.URL.String()
		if tab == h.Tab && h.page != nil {
			h.page.Form().SetFormValue("ob-address", tab.addressText)
		}
	} else if len(h.tabs) > 1 {
		h.CloseTab(ctx, tab.ID)
	}
	size := ""
	if d.Size >= 0 {
		size = fmt.Sprintf(" (%.1f MB)", float64(d.Size)/1e6)
	}
	h.offer = &offer{
		text:   fmt.Sprintf("Save %s%s from %s to %s?", d.Name, size, d.URL.Host, h.downloadDir),
		yes:    "Save",
		accept: func(context.Context) { h.startDownload(d) },
	}
	h.syncChrome(ctx)
}

// startDownload saves d in the background. The file is never opened.
func (h *browserHost) startDownload(d *resource.Download) {
	h.saving++
	h.message = "Saving " + d.Name + "…"
	client, dir, ctx, saved, wake := h.client, h.downloadDir, h.ctx, h.saved, h.wake
	go func() {
		message := ""
		if path, err := saveDownload(ctx, client, dir, d); err != nil {
			message = "Download failed: " + err.Error()
		} else {
			message = "Saved " + path
		}
		select {
		case saved <- message:
			if wake != nil {
				wake()
			}
		case <-ctx.Done():
		}
	}()
	h.scheduleFrame()
}

// saveDownload writes d into dir without replacing any file, adding " (1)" and
// so on to a taken name. A failed download leaves nothing behind.
func saveDownload(ctx context.Context, client *resource.Client, dir string, d *resource.Download) (path string, err error) {
	if dir == "" {
		return "", errors.New("no home directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.New("cannot create " + dir)
	}
	ext := filepath.Ext(d.Name)
	stem := strings.TrimSuffix(d.Name, ext)
	var file *os.File
	for i := 0; i < 1000; i++ {
		name := d.Name
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		path = filepath.Join(dir, name)
		file, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return "", errors.New("cannot create the file")
	}
	err = client.Save(ctx, d, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// offerAddress shows where a mailto: link points. No other program is started.
func (h *browserHost) offerAddress(ctx context.Context, link *url.URL) {
	address, err := url.PathUnescape(link.Opaque)
	address = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, address)
	if err != nil || address == "" {
		h.message = "this email link has no address"
		h.syncChrome(ctx)
		return
	}
	h.offer = &offer{
		text: "Email address: " + address,
		yes:  "Copy",
		accept: func(context.Context) {
			h.message = "Address copied"
			if err := ownframe.Write(address); err != nil {
				h.message = "Clipboard unavailable"
			}
		},
	}
	h.syncChrome(ctx)
}
