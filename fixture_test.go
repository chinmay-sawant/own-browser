package browser

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedStartPage(t *testing.T) {
	want, err := os.ReadFile("testdata/site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	got, err := StartPage()
	if err != nil {
		t.Fatal(err)
	}
	if got == "" || got != string(want) {
		t.Fatal("embedded start page differs from the rendering fixture")
	}
}

func TestMissingStartPage(t *testing.T) {
	_, err := readStartPage(fstest.MapFS{})
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "testdata/site/index.html") {
		t.Fatalf("missing fixture error = %v, want missing file with start page path", err)
	}
}
