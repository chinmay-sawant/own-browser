package shell

import (
	"net/url"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/resource"
)

func TestBuildYouTubeSSRHomepageAndSearch(t *testing.T) {
	u, _ := url.Parse("https://www.youtube.com/")
	homeHTML := `<!doctype html><html><body><ytd-app></ytd-app><script>var ytInitialData = {"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"richGridRenderer":{"contents":[{"richItemRenderer":{"content":{"feedNudgeRenderer":{"title":{"runs":[{"text":"Try searching to get started"}]},"subtitle":{"runs":[{"text":"Start watching videos to build a feed."}]}}}}}]}}}}]}}};</script></body></html>`

	out, ok := buildYouTubeSSR(u, homeHTML)
	if !ok {
		t.Fatal("expected buildYouTubeSSR to trigger on YouTube homepage")
	}
	if !strings.Contains(out, "Try searching to get started") {
		t.Fatalf("expected feed nudge title in output:\n%s", out)
	}
	if !strings.Contains(out, `action="https://www.youtube.com/results"`) {
		t.Fatalf("expected search form in output:\n%s", out)
	}

	searchURL, _ := url.Parse("https://www.youtube.com/results?search_query=golang")
	searchHTML := `<!doctype html><html><body><ytd-app></ytd-app><script>var ytInitialData = {"contents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[{"videoRenderer":{"videoId":"abc123XYZ","title":{"runs":[{"text":"Go in 100 Seconds"}]},"ownerText":{"runs":[{"text":"Fireship"}]},"shortViewCountText":{"simpleText":"1.2M views"},"lengthText":{"simpleText":"2:34"}}}]}}]}}};</script></body></html>`

	outSearch, ok := buildYouTubeSSR(searchURL, searchHTML)
	if !ok {
		t.Fatal("expected buildYouTubeSSR to trigger on YouTube search")
	}
	for _, want := range []string{"Go in 100 Seconds", "Fireship", "1.2M views", "https://www.youtube.com/watch?v=abc123XYZ", "https://i.ytimg.com/vi/abc123XYZ/hqdefault.jpg"} {
		if !strings.Contains(outSearch, want) {
			t.Errorf("search SSR missing %q", want)
		}
	}

	otherURL, _ := url.Parse("https://example.com/")
	if _, ok := buildYouTubeSSR(otherURL, homeHTML); ok {
		t.Fatal("expected non-YouTube URL not to trigger YouTube SSR")
	}

	watchURL, _ := url.Parse("https://www.youtube.com/watch?v=zOjov-2OZ0E")
	watchHTML := `<!doctype html><html><body><ytd-app></ytd-app><script>var ytInitialPlayerResponse = {"videoDetails":{"videoId":"zOjov-2OZ0E","title":"Intro to CS","author":"freeCodeCamp.org","viewCount":"12006474","lengthSeconds":"7149","shortDescription":"Learn programming basics."}}; var ytInitialData = {"contents":{"twoColumnWatchNextResults":{"secondaryResults":{"secondaryResults":{"results":[{"lockupViewModel":{"contentId":"HIj8wU_rGIU","contentType":"LOCKUP_CONTENT_TYPE_VIDEO","metadata":{"lockupMetadataViewModel":{"title":{"content":"How to Start Coding"},"metadata":{"contentMetadataViewModel":{"metadataRows":[{"metadataParts":[{"text":{"content":"Intellipaat"}}]},{"metadataParts":[{"text":{"content":"2.1M views"}},{"text":{"content":"3 years ago"}}]}]}}}},"contentImage":{"thumbnailViewModel":{"image":{"sources":[{"url":"https://i.ytimg.com/vi/HIj8wU_rGIU/hqdefault.jpg"}]},"overlays":[{"thumbnailBottomOverlayViewModel":{"badges":[{"thumbnailBadgeViewModel":{"text":"33:08"}}]}}]}}}}]}}}}};</script></body></html>`

	outWatch, ok := buildYouTubeSSR(watchURL, watchHTML)
	if !ok {
		t.Fatal("expected buildYouTubeSSR to trigger on YouTube watch page")
	}
	for _, want := range []string{"Intro to CS", "freeCodeCamp.org", "12,006,474 views", "1:59:09", "Learn programming basics.", "Up next", "How to Start Coding", "Intellipaat", "33:08"} {
		if !strings.Contains(outWatch, want) {
			t.Errorf("watch SSR missing %q", want)
		}
	}
}

func TestYouTubeNativePlayerLayout(t *testing.T) {
	u, _ := url.Parse("https://www.youtube.com/watch?v=example")
	body, _ := splitHTMLBodyAndStyle(`<div id="movie_player"><div><video src="blob:example"></video></div><button>duplicate</button></div><p>description</p>`, u)
	if strings.Contains(body, "duplicate") || !strings.Contains(body, "ob-video-img-0") || !strings.Contains(body, "description") {
		t.Fatal(body)
	}
}

func TestExploreOnlyForEmptyYouTubeHome(t *testing.T) {
	home, _ := url.Parse("https://www.youtube.com/")
	const empty = "<script>var ytInitialData = {};</script>"
	loader := fakeLoader(func(u *url.URL) (resource.Response, error) {
		body := empty
		if u.Path == "/results" {
			topic := u.Query().Get("search_query")
			body = `<script>var ytInitialData = {"videoRenderer":{"videoId":"` + topic + `","title":{"simpleText":"` + topic + `"}}};</script>`
		}
		return resource.Response{URL: u, Status: 200, Body: body}, nil
	})
	entry, _, err := loadDocument(t.Context(), loader, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if entry.URL.String() != home.String() {
		t.Fatal(entry.URL)
	}
	for _, want := range []string{"Explore", "watch?v=Science", "watch?v=Technology", "watch?v=Travel"} {
		if !strings.Contains(entry.HTML, want) {
			t.Errorf("missing %s", want)
		}
	}
	ctx := resource.WithForm(t.Context(), "foo=bar", home)
	entry, _, err = loadDocument(ctx, loader, home, false)
	if err != nil || strings.Contains(entry.HTML, "watch?v=") {
		t.Fatalf("unexpected secondary POST: %v", err)
	}
}

func TestYouTubeQualityChoices(t *testing.T) {
	u, _ := url.Parse("https://www.youtube.com/watch?v=example")
	out, ok := buildYouTubeSSR(u, `<script src="/s/player/id/base.js"></script><script>var ytInitialData = {}; var ytInitialPlayerResponse = {"videoDetails":{"lengthSeconds":"60"},"streamingData":{"adaptiveFormats":[{"height":360},{"height":720},{"height":720},{"audioChannels":2}]}};</script>`)
	if !ok || strings.Count(out, `id="yt-quality-720"`) != 1 || !strings.Contains(out, `id="yt-quality-360"`) || strings.Contains(out, `id="yt-quality-1080"`) {
		t.Fatal("quality choices do not match offered streams")
	}
}
