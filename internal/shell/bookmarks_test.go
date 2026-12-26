package shell

// The browser ships no bookmarks, so the toolbar tests bring their own.
func init() {
	bookmarks = []bookmark{
		{Label: "Demo", URL: "https://a.test/start"},
		{Label: "SQLite", URL: "https://sqlite.org/"},
		{Label: "Go Docs", URL: "https://go.dev/doc/effective_go"},
		{Label: "Wikipedia", URL: "https://en.wikipedia.org/wiki/Portable_Network_Graphics"},
		{Label: "Ana de Armas", URL: "https://en.wikipedia.org/wiki/Ana_de_Armas"},
		{Label: "HN", URL: "https://news.ycombinator.com/"},
		{Label: "NPR", URL: "https://www.npr.org/"},
		{Label: "Example", URL: "https://example.com/"},
	}
}
