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

// ScriptFixture holds immutable HTML obtained directly from the embedded site.
// The zero value authorizes no scripts, even for a matching final URL.
type ScriptFixture struct{ source string }

func (f ScriptFixture) Trusted() bool  { return f.source != "" }
func (f ScriptFixture) Source() string { return f.source }

// Chapter returns a bundled document by its URL path.
func Chapter(path string) (string, error) {
	body, _, err := LoadChapter(path)
	return body, err
}

// LoadChapter only authorizes the interactive examples. No caller-supplied
// HTML, redirect target or filesystem path can become a script source.
func LoadChapter(path string) (string, ScriptFixture, error) {
	var name string
	var interactive bool
	switch path {
	case "/book/index.html":
		name = "index"
	case "/book/next.html":
		name = "chapter"
	case "/notes/index.html":
		name = "notes"
	case "/d1", "/d2", "/e", "/events":
		name, interactive = path[1:], true
	default:
		return "", ScriptFixture{}, fs.ErrNotExist
	}
	b, err := site.ReadFile("testdata/site/" + name + ".html")
	source := string(b)
	var f ScriptFixture
	if err == nil && interactive {
		f.source = source
	}
	return source, f, err
}
