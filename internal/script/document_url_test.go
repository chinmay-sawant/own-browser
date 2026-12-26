package script

import (
	"net/http"
	"testing"
)

// Scripts build request addresses from document.URL, so it must be the page's.
func TestDocumentURLIsThePageAddress(t *testing.T) {
	rt := browserRuntime(t, "<p></p>", pageOptions(func(*http.Request) (*http.Response, error) {
		return reply(200, "text/plain", ""), nil
	}))
	runJS(t, rt, `console.log(document.URL, document.documentURI, document.location.href)`)
	const want = "https://a.test/todo/"
	checkLog(t, rt, want+" "+want+" "+want)
}
