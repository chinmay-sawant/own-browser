package shell

import (
	"testing"

	"golang.org/x/net/html"
)

func TestKeepDataAttr(t *testing.T) {
	for key, want := range map[string]bool{
		"data-theme": true, "data-state": true,
		"data-action": false, "data-bind": false, "data-ownframe-field": false,
		"data-ob-orig-src": false, "onclick": false,
	} {
		if got := keepDataAttr(html.Attribute{Key: key, Val: "x"}); got != want {
			t.Errorf("keepDataAttr(%s) = %v, want %v", key, got, want)
		}
	}
}
