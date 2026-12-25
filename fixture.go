// Package browser bundles the offline start page for Own Browser.
package browser

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed testdata/site/*.html
var site embed.FS

// StartPage returns the bundled HTML without reading the working directory.
func StartPage() (string, error) {
	return readStartPage(site)
}

func readStartPage(files fs.FS) (string, error) {
	source, err := fs.ReadFile(files, "testdata/site/index.html")
	if err != nil {
		return "", fmt.Errorf("load start page: %w", err)
	}
	return string(source), nil
}

// Chapter returns a bundled document by its URL path. Only the browser can
// select this source. The path is never used to open a file on the host.
func Chapter(path string) (string, error) {
	var name string
	switch path {
	case "/book/index.html":
		return StartPage()
	case "/book/next.html":
		name = "chapter"
	case "/notes/index.html":
		name = "notes"
	default:
		return "", fs.ErrNotExist
	}
	b, err := site.ReadFile("testdata/site/" + name + ".html")
	return string(b), err
}
