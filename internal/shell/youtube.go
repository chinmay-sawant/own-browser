package shell

import (
	"context"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ytVideoItem struct {
	ID        string
	Title     string
	Channel   string
	Views     string
	Published string
	Duration  string
	ThumbURL  string
}

type ytNudge struct {
	Title    string
	Subtitle string
}

type ytWatchInfo struct {
	Qualities          []int
	VideoID            string
	Title              string
	Channel            string
	Views              string
	Date               string
	Duration           string
	Description        string
	ThumbURL           string
	PlayerScriptURL    string
	PlayerResponseJSON string
	YTCfgJSON          string
}

func isYouTubeHost(u *url.URL) bool {
	if u == nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "www.youtube.com" || h == "youtube.com" || h == "m.youtube.com"
}

// buildYouTubeSSR extracts ytInitialData from YouTube's Polymer SPA shell
// (<ytd-app>) and renders a static HTML fallback with working search,
// feed nudge, video cards, and watch-page summary.
func buildYouTubeSSR(u *url.URL, rawHTML string) (string, bool) {
	return renderYouTube(u, rawHTML, nil)
}

// Use ordinary search results only when the signed-out Home response has no feed.
func exploreYouTube(ctx context.Context, client loader) []ytVideoItem {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	topics := []string{"Science", "Technology", "Travel"}
	groups := make([][]ytVideoItem, len(topics))
	var wg sync.WaitGroup
	for i, topic := range topics {
		wg.Go(func() {
			u, _ := url.Parse("https://www.youtube.com/results?search_query=" + url.QueryEscape(topic))
			resp, err := client.Load(ctx, u)
			if err != nil || !isYouTubeHost(resp.URL) || resp.Status != 200 {
				return
			}
			blob, ok := extractYouTubeJSON(resp.Body, "ytInitialData")
			var data any
			if !ok || json.Unmarshal([]byte(blob), &data) != nil {
				return
			}
			walkYouTubeData(data, 0, &groups[i], map[string]bool{}, &ytNudge{}, &ytWatchInfo{})
		})
	}
	wg.Wait()
	var items []ytVideoItem
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		for _, group := range groups {
			if i < len(group) && !seen[group[i].ID] {
				items = append(items, group[i])
				seen[group[i].ID] = true
			}
		}
	}
	return items
}

func renderYouTube(u *url.URL, rawHTML string, explore func() []ytVideoItem) (string, bool) {
	if !isYouTubeHost(u) {
		return "", false
	}
	if !strings.Contains(rawHTML, "<ytd-app") && !strings.Contains(rawHTML, "ytInitialData") {
		return "", false
	}
	jsonBlob, ok := extractYouTubeJSON(rawHTML, "ytInitialData")
	if !ok {
		return "", false
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(jsonBlob), &data); err != nil {
		return "", false
	}

	var videos []ytVideoItem
	seen := make(map[string]bool)
	var nudge ytNudge
	var watch ytWatchInfo
	if u.Path == "/watch" {
		watch.VideoID = u.Query().Get("v")
		if watch.VideoID != "" {
			watch.ThumbURL = "https://i.ytimg.com/vi/" + url.PathEscape(watch.VideoID) + "/hqdefault.jpg"
		}
		if prBlob, ok := extractYouTubeJSON(rawHTML, "ytInitialPlayerResponse"); ok {
			watch.PlayerResponseJSON = prBlob
			var pr map[string]any
			if err := json.Unmarshal([]byte(prBlob), &pr); err == nil {
				populateWatchFromPlayerResponse(pr, &watch)
			}
		}
		watch.PlayerScriptURL = extractYouTubePlayerScriptURL(rawHTML)
		watch.YTCfgJSON = extractYouTubeCfgJSON(rawHTML)
	}

	walkYouTubeData(data, 0, &videos, seen, &nudge, &watch)

	query := strings.TrimSpace(u.Query().Get("search_query"))
	fallback := false
	if explore != nil && len(videos) == 0 && (u.Path == "/" || u.Path == "") && query == "" && u.Scheme == "https" {
		videos = explore()
		fallback = len(videos) > 0
	}
	pageTitle := "YouTube"
	if watch.Title != "" {
		pageTitle = watch.Title + " - YouTube"
	} else if query != "" {
		pageTitle = query + " - YouTube"
	}

	start := youTubeStart(u)
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>`)
	b.WriteString(stdhtml.EscapeString(pageTitle))
	b.WriteString(`</title><style>
* { box-sizing: border-box; }
body { margin: 0; padding: 0; font-family: sans-serif; background: #ffffff; color: #0f0f0f; }
.yt-header { display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 12px 24px; border-bottom: 1px solid #e5e5e5; background: #ffffff; }
.yt-brand, .yt-header-space { width: 128px; }
.yt-brand { display: inline-flex; align-items: center; gap: 8px; text-decoration: none; color: #0f0f0f; font-size: 20px; font-weight: 700; letter-spacing: -0.5px; }
.yt-play { display: inline-flex; align-items: center; justify-content: center; width: 32px; height: 22px; background: #ff0000; color: #ffffff; border-radius: 6px; font-size: 12px; font-weight: 700; }
.yt-search-form { display: flex; align-items: center; flex: 1 1 auto; max-width: 560px; }
.yt-search-input { flex: 1 1 auto; min-width: 0; height: 38px; line-height: 36px; padding: 0 14px; border: 1px solid #cccccc; border-radius: 20px 0 0 20px; font-size: 15px; color: #0f0f0f; background: #ffffff; }
.yt-search-btn { height: 38px; padding: 0 20px; border: 1px solid #cccccc; border-left: none; border-radius: 0 20px 20px 0; background: #f8f8f8; color: #0f0f0f; font-size: 14px; font-weight: 600; cursor: pointer; }
.yt-chips { display: flex; flex-wrap: wrap; gap: 8px; padding: 12px 24px; border-bottom: 1px solid #f0f0f0; background: #ffffff; }
.yt-chip { display: inline-block; padding: 6px 14px; border-radius: 8px; background: #f2f2f2; color: #0f0f0f; text-decoration: none; font-size: 13px; font-weight: 600; }
.yt-chip-active { background: #0f0f0f; color: #ffffff; }
.yt-main { padding: 20px 24px; }
.yt-welcome { display: flex; justify-content: center; padding: 40px 0; }
.yt-nudge { width: 100%; max-width: 560px; padding: 32px 28px; border: 1px solid #e5e5e5; border-radius: 16px; background: #f9f9f9; text-align: center; }
.yt-nudge h1 { margin: 0 0 10px 0; font-size: 24px; color: #0f0f0f; }
.yt-nudge p { margin: 0; font-size: 15px; line-height: 22px; color: #606060; }
.yt-grid { display: flex; flex-wrap: wrap; gap: 20px; }
.yt-card { width: 320px; flex: 1 1 320px; max-width: 500px; background: #ffffff; }
.yt-thumb-link { display: block; text-decoration: none; color: inherit; }
.yt-thumb { display: block; width: 100%; aspect-ratio: 16 / 9; object-fit: cover; border-radius: 12px; background: #e5e5e5; }
.yt-title { display: block; margin: 10px 0 4px 0; font-size: 15px; font-weight: 600; line-height: 21px; color: #0f0f0f; text-decoration: none; }
.yt-meta { font-size: 13px; line-height: 18px; color: #606060; }
.yt-watch-table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.yt-watch-primary { width: 66%; vertical-align: top; padding-right: 24px; }
.yt-watch-sidebar { width: 34%; vertical-align: top; }
#movie_player { width: 100%; overflow: hidden; }
#movie_player .ob-video-wrap { max-width: none; }
#movie_player .ob-video-frame { max-width: none; max-height: none; aspect-ratio: 16 / 9; }
.yt-watch-thumb { display: block; width: 100%; height: 420px; object-fit: cover; border-radius: 12px; background: #0f0f0f; }
.yt-playback-note { margin: 10px 0 0 0; padding: 10px 14px; border-radius: 8px; background: #fff8e6; border: 1px solid #f0d58c; color: #5c4300; font-size: 13px; }
.yt-quality { display:flex; align-items:center; flex-wrap:wrap; gap:6px; margin:10px 0; color:#555; font-size:13px; }
.yt-quality button { padding:5px 10px; background:#eee; color:#161616; border:0; border-radius:6px; cursor:pointer; font-size:13px; }
.yt-quality button.selected { background:#181818; color:white; }
.yt-watch-title { margin: 14px 0 8px 0; font-size: 20px; font-weight: 700; line-height: 26px; color: #0f0f0f; }
.yt-watch-meta { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 14px; font-size: 14px; color: #0f0f0f; font-weight: 600; }
.yt-watch-meta span { color: #606060; font-weight: 400; }
.yt-watch-desc { padding: 14px 16px; border-radius: 12px; background: #f2f2f2; color: #0f0f0f; font-size: 14px; line-height: 20px; white-space: pre-wrap; }
.yt-side-list { display: flex; flex-direction: column; gap: 12px; }
.yt-side-card { display: flex; gap: 10px; align-items: flex-start; text-decoration: none; color: inherit; }
.yt-side-thumb { display: block; width: 168px; height: 94px; flex: 0 0 168px; object-fit: contain; border-radius: 8px; background: #e5e5e5; }
.yt-side-info { flex: 1 1 auto; min-width: 0; }
.yt-side-title { display: block; margin: 0 0 4px 0; font-size: 14px; font-weight: 600; line-height: 19px; color: #0f0f0f; text-decoration: none; }
.yt-section-heading { margin: 0 0 14px 0; font-size: 17px; font-weight: 700; color: #0f0f0f; }
@media (max-width: 960px) {
  .yt-watch-table, .yt-watch-table tbody, .yt-watch-table tr, .yt-watch-primary, .yt-watch-sidebar { display: block; width: 100%; }
  .yt-watch-primary { padding-right: 0; }
  .yt-watch-sidebar { margin-top: 24px; }
  .yt-header-space { display: none; }
}
</style></head><body>`)

	// Header with YouTube brand and working search form.
	b.WriteString(`<div class="yt-header">`)
	b.WriteString(`<a class="yt-brand" href="https://www.youtube.com/"><span class="yt-play">&#9654;</span><span>YouTube</span></a>`)
	b.WriteString(`<form class="yt-search-form" action="https://www.youtube.com/results" method="get">`)
	b.WriteString(`<input class="yt-search-input" type="text" name="search_query" placeholder="Search YouTube" value="`)
	b.WriteString(stdhtml.EscapeString(query))
	b.WriteString(`"><button class="yt-search-btn" type="submit">Search</button></form><div class="yt-header-space"></div>`)
	b.WriteString(`</div>`)

	// Quick topic chips.
	topics := []string{"Music", "Programming", "Science", "Gaming", "News", "Documentaries"}
	b.WriteString(`<div class="yt-chips">`)
	homeClass := "yt-chip"
	if query == "" && watch.VideoID == "" {
		homeClass = "yt-chip yt-chip-active"
	}
	b.WriteString(`<a class="` + homeClass + `" href="https://www.youtube.com/">Home</a>`)
	for _, topic := range topics {
		cls := "yt-chip"
		if strings.EqualFold(query, topic) {
			cls = "yt-chip yt-chip-active"
		}
		href := "https://www.youtube.com/results?search_query=" + url.QueryEscape(topic)
		b.WriteString(`<a class="` + cls + `" href="` + stdhtml.EscapeString(href) + `">` + stdhtml.EscapeString(topic) + `</a>`)
	}
	b.WriteString(`</div>`)

	b.WriteString(`<div class="yt-main">`)

	if watch.VideoID != "" {
		b.WriteString(`<table class="yt-watch-table"><tr><td class="yt-watch-primary" valign="top">`)
		if watch.PlayerScriptURL != "" && watch.PlayerResponseJSON != "" {
			b.WriteString(`<div class="yt-player-host"><div id="movie_player"></div></div>`)
			if len(watch.Qualities) > 0 {
				b.WriteString(`<div class="yt-quality">Quality <button type="button" id="yt-quality-0">Auto</button>`)
				for _, height := range watch.Qualities {
					fmt.Fprintf(&b, `<button type="button" id="yt-quality-%d">%dp</button>`, height, height)
				}
				b.WriteString(`</div>`)
			}
		} else if watch.ThumbURL != "" {
			b.WriteString(`<img class="yt-watch-thumb" src="` + stdhtml.EscapeString(watch.ThumbURL) + `" alt="` + stdhtml.EscapeString(watch.Title) + `">`)
		}
		title := watch.Title
		if title == "" {
			title = "Video " + watch.VideoID
		}
		b.WriteString(`<h1 class="yt-watch-title">` + stdhtml.EscapeString(title) + `</h1>`)
		b.WriteString(`<div class="yt-watch-meta">`)
		if watch.Channel != "" {
			b.WriteString(stdhtml.EscapeString(watch.Channel))
		}
		var details []string
		if watch.Views != "" {
			details = append(details, watch.Views)
		}
		if watch.Date != "" {
			details = append(details, watch.Date)
		}
		if watch.Duration != "" {
			details = append(details, watch.Duration)
		}
		if len(details) > 0 {
			b.WriteString(`<span>` + stdhtml.EscapeString(strings.Join(details, " • ")) + `</span>`)
		}
		b.WriteString(`</div>`)
		if watch.Description != "" {
			desc := watch.Description
			if len(desc) > 1200 {
				desc = desc[:1200] + "…"
			}
			b.WriteString(`<div class="yt-watch-desc">` + stdhtml.EscapeString(desc) + `</div>`)
		}
		b.WriteString(`</td>`)
		if len(videos) > 0 {
			b.WriteString(`<td class="yt-watch-sidebar" valign="top"><h2 class="yt-section-heading">Up next</h2><div class="yt-side-list">`)
			for _, v := range videos {
				href := "https://www.youtube.com/watch?v=" + url.QueryEscape(v.ID)
				b.WriteString(`<div class="yt-side-card">`)
				b.WriteString(`<a href="` + stdhtml.EscapeString(href) + `"><img class="yt-side-thumb" src="` + stdhtml.EscapeString(v.ThumbURL) + `" alt="` + stdhtml.EscapeString(v.Title) + `"></a>`)
				b.WriteString(`<div class="yt-side-info">`)
				b.WriteString(`<a class="yt-side-title" href="` + stdhtml.EscapeString(href) + `">` + stdhtml.EscapeString(v.Title) + `</a>`)
				if v.Channel != "" {
					b.WriteString(`<div class="yt-meta">` + stdhtml.EscapeString(v.Channel) + `</div>`)
				}
				var stats []string
				if v.Views != "" {
					stats = append(stats, v.Views)
				}
				if v.Published != "" {
					stats = append(stats, v.Published)
				}
				if v.Duration != "" {
					stats = append(stats, v.Duration)
				}
				if len(stats) > 0 {
					b.WriteString(`<div class="yt-meta">` + stdhtml.EscapeString(strings.Join(stats, " • ")) + `</div>`)
				}
				b.WriteString(`</div></div>`)
			}
			b.WriteString(`</div></td>`)
		}
		b.WriteString(`</tr></table>`)
	} else if fallback {
		b.WriteString(`<h2 class="yt-section-heading">Explore</h2>`)
	} else if query != "" {
		b.WriteString(`<h2 class="yt-section-heading">Results for “` + stdhtml.EscapeString(query) + `”</h2>`)
	}

	if watch.VideoID == "" && len(videos) > 0 {
		b.WriteString(`<div class="yt-grid">`)
		for _, v := range videos {
			href := "https://www.youtube.com/watch?v=" + url.QueryEscape(v.ID)
			b.WriteString(`<div class="yt-card">`)
			b.WriteString(`<a class="yt-thumb-link" href="` + stdhtml.EscapeString(href) + `">`)
			b.WriteString(`<img class="yt-thumb" src="` + stdhtml.EscapeString(v.ThumbURL) + `" alt="` + stdhtml.EscapeString(v.Title) + `">`)
			b.WriteString(`</a>`)
			b.WriteString(`<a class="yt-title" href="` + stdhtml.EscapeString(href) + `">` + stdhtml.EscapeString(v.Title) + `</a>`)
			if v.Channel != "" {
				b.WriteString(`<div class="yt-meta">` + stdhtml.EscapeString(v.Channel) + `</div>`)
			}
			var stats []string
			if v.Views != "" {
				stats = append(stats, v.Views)
			}
			if v.Published != "" {
				stats = append(stats, v.Published)
			}
			if v.Duration != "" {
				stats = append(stats, v.Duration)
			}
			if len(stats) > 0 {
				b.WriteString(`<div class="yt-meta">` + stdhtml.EscapeString(strings.Join(stats, " • ")) + `</div>`)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
	} else if watch.VideoID == "" {
		title := nudge.Title
		if title == "" {
			title = "Try searching to get started"
		}
		subtitle := nudge.Subtitle
		if subtitle == "" {
			subtitle = "Search for videos above or choose a topic to browse."
		}
		b.WriteString(`<div class="yt-welcome"><div class="yt-nudge">`)
		b.WriteString(`<h1>` + stdhtml.EscapeString(title) + `</h1>`)
		b.WriteString(`<p>` + stdhtml.EscapeString(subtitle) + `</p></div>`)
		b.WriteString(`</div>`)
	}

	b.WriteString(`</div>`)
	if watch.VideoID != "" && watch.PlayerScriptURL != "" && watch.PlayerResponseJSON != "" {
		cfgJSON := watch.YTCfgJSON
		if cfgJSON == "" {
			cfgJSON = "{}"
		}
		b.WriteString(`<script>
window.ytcfg = window.ytcfg || {
  data_: ` + safeInlineScriptJSON(cfgJSON) + `,
  get: function(k, def) { return k in this.data_ ? this.data_[k] : def; },
  set: function(k, v) { if (typeof k === "object" && k) Object.assign(this.data_, k); else this.data_[k] = v; }
};
window.ytInitialPlayerResponse = ` + safeInlineScriptJSON(watch.PlayerResponseJSON) + `;
</script>`)
		b.WriteString(`<script src="` + stdhtml.EscapeString(watch.PlayerScriptURL) + `"></script>`)
		b.WriteString(`<script>
try {
  if (window.yt && window.yt.player && window.yt.player.Application && typeof window.yt.player.Application.create === "function") {
    var cfgs = (window.ytcfg && window.ytcfg.get("WEB_PLAYER_CONTEXT_CONFIGS")) || {};
    var ctxCfg = cfgs.WEB_PLAYER_CONTEXT_CONFIG_ID_KEVLAR_WATCH || Object.values(cfgs)[0] || {};
    /*ob-playback*/
    const response = window.ytInitialPlayerResponse;
    const formats = (response.streamingData || {}).adaptiveFormats || [];
    const prefs = window._obPrefs || {start: ` + strconv.Itoa(start) + `,quality: formats.some(f => f.height === 720) ? 720 : 0};
    const quality = ({144:"tiny",240:"small",360:"medium",480:"large",720:"hd720",1080:"hd1080"})[prefs.quality];
    for (const button of document.querySelectorAll(".yt-quality button")) {
      button.className = button.id === "yt-quality-" + prefs.quality ? "selected" : "";
    }
    const player = window._obYTPlayer = window.yt.player.Application.create("movie_player", {
      args: {vq: quality || "auto", start: prefs.start, raw_player_response: response},
      assets: { js: ` + strconv.Quote(watch.PlayerScriptURL) + ` }
    }, ctxCfg);

    function selectQuality() {
      const el = document.querySelector(".html5-video-player") || document.getElementById("movie_player");
      if (quality && el && typeof el.setPlaybackQualityRange === "function") {
        el.setPlaybackQualityRange(quality, quality);
      }
    }
    selectQuality();
    if (player && typeof player.playVideo === "function") player.playVideo();
    setTimeout(selectQuality,100);
    setTimeout(selectQuality,1500);
    var lastTime = -1;
    setInterval(function() {
      var video = document.querySelector("video");
      if (!video || video.currentTime === lastTime) return;
      lastTime = video.currentTime;
      video.dispatchEvent(new Event("timeupdate"));
    }, 250);
  }
} catch (e) {
  console.error("yt-player-boot", String(e));
}
</script>`)
	}
	b.WriteString(`</body></html>`)
	return b.String(), true
}

func youTubeStart(u *url.URL) int {
	if !isYouTubeHost(u) || u.Path != "/watch" {
		return 0
	}
	t, err := strconv.Atoi(strings.TrimSuffix(u.Query().Get("t"), "s"))
	if err != nil || t < 0 || t > 2592000 {
		return 0
	}
	return t
}

func extractYouTubePlayerScriptURL(rawHTML string) string {
	const needle = "/s/player/"
	pos := 0
	for {
		idx := strings.Index(rawHTML[pos:], needle)
		if idx < 0 {
			return ""
		}
		start := pos + idx
		end := strings.IndexAny(rawHTML[start:], "\"'<> \t\r\n")
		if end < 0 {
			return ""
		}
		candidate := rawHTML[start : start+end]
		if strings.HasSuffix(candidate, "/base.js") {
			return "https://www.youtube.com" + candidate
		}
		pos = start + end
	}
}

func extractYouTubeCfgJSON(rawHTML string) string {
	const marker = "ytcfg.set({"
	idx := strings.Index(rawHTML, marker)
	if idx < 0 {
		return ""
	}
	objStart := idx + len("ytcfg.set(")
	depth, inStr, esc := 0, false, false
	for i := objStart; i < len(rawHTML); i++ {
		c := rawHTML[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rawHTML[objStart : i+1]
			}
		}
	}
	return ""
}

func safeInlineScriptJSON(raw string) string {
	return strings.ReplaceAll(raw, "</", `<\/`)
}

// extractYouTubeJSON extracts the balanced JSON object assigned to varName
// (e.g. `var ytInitialData = {...};`).
func extractYouTubeJSON(rawHTML, varName string) (string, bool) {
	markers := []string{
		"var " + varName + " = ",
		"var " + varName + "=",
		`window["` + varName + `"] = `,
		varName + " = ",
	}
	idx := -1
	for _, m := range markers {
		if pos := strings.Index(rawHTML, m); pos >= 0 {
			idx = pos + len(m)
			break
		}
	}
	if idx < 0 {
		return "", false
	}
	for idx < len(rawHTML) && (rawHTML[idx] == ' ' || rawHTML[idx] == '\t' || rawHTML[idx] == '\n' || rawHTML[idx] == '\r') {
		idx++
	}
	if idx >= len(rawHTML) || rawHTML[idx] != '{' {
		return "", false
	}
	depth := 0
	inStr := false
	escaped := false
	for i := idx; i < len(rawHTML); i++ {
		c := rawHTML[i]
		if inStr {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rawHTML[idx : i+1], true
			}
		}
	}
	return "", false
}

func walkYouTubeData(v any, depth int, videos *[]ytVideoItem, seen map[string]bool, nudge *ytNudge, watch *ytWatchInfo) {
	if depth > 18 || len(*videos) >= 24 {
		return
	}
	switch node := v.(type) {
	case map[string]any:
		if r, ok := node["feedNudgeRenderer"].(map[string]any); ok && nudge.Title == "" {
			nudge.Title = ytText(r["title"])
			nudge.Subtitle = ytText(r["subtitle"])
		}
		if r, ok := node["videoPrimaryInfoRenderer"].(map[string]any); ok && watch.Title == "" {
			watch.Title = ytText(r["title"])
			watch.Date = ytText(r["dateText"])
			if vc, ok := r["viewCount"].(map[string]any); ok {
				if vcr, ok := vc["videoViewCountRenderer"].(map[string]any); ok {
					watch.Views = ytText(vcr["viewCount"])
				}
			}
		}
		if r, ok := node["videoSecondaryInfoRenderer"].(map[string]any); ok && watch.Channel == "" {
			if owner, ok := r["owner"].(map[string]any); ok {
				if vor, ok := owner["videoOwnerRenderer"].(map[string]any); ok {
					watch.Channel = ytText(vor["title"])
				}
			}
		}
		if r, ok := node["lockupViewModel"].(map[string]any); ok {
			if item, ok := parseYTLockupViewModel(r); ok && !seen[item.ID] && item.ID != watch.VideoID {
				seen[item.ID] = true
				*videos = append(*videos, item)
				if len(*videos) >= 24 {
					return
				}
			}
		}
		for _, key := range []string{"videoRenderer", "compactVideoRenderer", "gridVideoRenderer", "playlistVideoRenderer"} {
			if r, ok := node[key].(map[string]any); ok {
				if item, ok := parseYTVideoRenderer(r); ok && !seen[item.ID] && item.ID != watch.VideoID {
					seen[item.ID] = true
					*videos = append(*videos, item)
					if len(*videos) >= 24 {
						return
					}
				}
			}
		}
		for _, child := range node {
			walkYouTubeData(child, depth+1, videos, seen, nudge, watch)
			if len(*videos) >= 24 {
				return
			}
		}
	case []any:
		for _, child := range node {
			walkYouTubeData(child, depth+1, videos, seen, nudge, watch)
			if len(*videos) >= 24 {
				return
			}
		}
	}
}

func parseYTVideoRenderer(r map[string]any) (ytVideoItem, bool) {
	id, _ := r["videoId"].(string)
	title := ytText(r["title"])
	if id == "" || title == "" {
		return ytVideoItem{}, false
	}
	channel := ytText(r["ownerText"])
	if channel == "" {
		channel = ytText(r["longBylineText"])
	}
	if channel == "" {
		channel = ytText(r["shortBylineText"])
	}
	views := ytText(r["shortViewCountText"])
	if views == "" {
		views = ytText(r["viewCountText"])
	}
	thumb := ytThumbURL(r["thumbnail"], id)
	return ytVideoItem{
		ID:        id,
		Title:     title,
		Channel:   channel,
		Views:     views,
		Published: ytText(r["publishedTimeText"]),
		Duration:  ytText(r["lengthText"]),
		ThumbURL:  thumb,
	}, true
}

func ytText(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
		return ""
	}
	if s, ok := m["simpleText"].(string); ok && s != "" {
		return strings.TrimSpace(s)
	}
	if runs, ok := m["runs"].([]any); ok {
		var parts []string
		for _, run := range runs {
			if rm, ok := run.(map[string]any); ok {
				if t, ok := rm["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, ""))
	}
	return ""
}

func ytThumbURL(v any, videoID string) string {
	if m, ok := v.(map[string]any); ok {
		if list, ok := m["thumbnails"].([]any); ok && len(list) > 0 {
			// Pick the highest-res JPEG/PNG thumbnail (skip webp if possible, or take last).
			for i := len(list) - 1; i >= 0; i-- {
				if tm, ok := list[i].(map[string]any); ok {
					if u, ok := tm["url"].(string); ok && strings.HasPrefix(u, "https://") {
						if !strings.Contains(u, ".webp") {
							return u
						}
					}
				}
			}
		}
	}
	return fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", url.PathEscape(videoID))
}

func populateWatchFromPlayerResponse(pr map[string]any, watch *ytWatchInfo) {
	streaming, _ := pr["streamingData"].(map[string]any)
	formats, _ := streaming["adaptiveFormats"].([]any)
	available := map[int]bool{}
	for _, format := range formats {
		f, _ := format.(map[string]any)
		h, _ := f["height"].(float64)
		available[int(h)] = true
	}
	for _, h := range []int{144, 240, 360, 480, 720, 1080} {
		if available[h] {
			watch.Qualities = append(watch.Qualities, h)
		}
	}
	vd, ok := pr["videoDetails"].(map[string]any)
	if !ok {
		return
	}
	if s, _ := vd["title"].(string); s != "" && watch.Title == "" {
		watch.Title = s
	}
	if s, _ := vd["author"].(string); s != "" && watch.Channel == "" {
		watch.Channel = s
	}
	if s, _ := vd["viewCount"].(string); s != "" && watch.Views == "" {
		watch.Views = formatYTViews(s)
	}
	if s, _ := vd["lengthSeconds"].(string); s != "" && watch.Duration == "" {
		watch.Duration = formatYTDuration(s)
	}
	if s, _ := vd["shortDescription"].(string); s != "" && watch.Description == "" {
		watch.Description = strings.TrimSpace(s)
	}
}

func formatYTViews(raw string) string {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return raw
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String() + " views"
}

func formatYTDuration(raw string) string {
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return ""
	}
	h := secs / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func parseYTLockupViewModel(r map[string]any) (ytVideoItem, bool) {
	id, _ := r["contentId"].(string)
	if id == "" {
		return ytVideoItem{}, false
	}
	if ct, _ := r["contentType"].(string); ct != "" && ct != "LOCKUP_CONTENT_TYPE_VIDEO" {
		return ytVideoItem{}, false
	}
	var title, channel, views, published, duration string
	if metaWrap, ok := r["metadata"].(map[string]any); ok {
		if lm, ok := metaWrap["lockupMetadataViewModel"].(map[string]any); ok {
			if t, ok := lm["title"].(map[string]any); ok {
				title, _ = t["content"].(string)
			}
			if innerMeta, ok := lm["metadata"].(map[string]any); ok {
				if cm, ok := innerMeta["contentMetadataViewModel"].(map[string]any); ok {
					if rows, ok := cm["metadataRows"].([]any); ok {
						for ri, row := range rows {
							rm, ok := row.(map[string]any)
							if !ok {
								continue
							}
							parts, _ := rm["metadataParts"].([]any)
							for pi, p := range parts {
								pm, ok := p.(map[string]any)
								if !ok {
									continue
								}
								txt, ok := pm["text"].(map[string]any)
								if !ok {
									continue
								}
								val, _ := txt["content"].(string)
								val = strings.TrimSpace(val)
								if val == "" {
									continue
								}
								if ri == 0 && channel == "" {
									channel = val
								} else if ri >= 1 {
									if pi == 0 && views == "" {
										views = val
									} else if published == "" {
										published = val
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if title == "" {
		return ytVideoItem{}, false
	}
	thumb := fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", url.PathEscape(id))
	if ci, ok := r["contentImage"].(map[string]any); ok {
		if tvm, ok := ci["thumbnailViewModel"].(map[string]any); ok {
			if img, ok := tvm["image"].(map[string]any); ok {
				if sources, ok := img["sources"].([]any); ok {
					for i := len(sources) - 1; i >= 0; i-- {
						if sm, ok := sources[i].(map[string]any); ok {
							if u, _ := sm["url"].(string); strings.HasPrefix(u, "https://") && !strings.Contains(u, ".webp") {
								thumb = u
								break
							}
						}
					}
				}
			}
			if overlays, ok := tvm["overlays"].([]any); ok {
				for _, ov := range overlays {
					ovm, ok := ov.(map[string]any)
					if !ok {
						continue
					}
					bov, ok := ovm["thumbnailBottomOverlayViewModel"].(map[string]any)
					if !ok {
						continue
					}
					badges, _ := bov["badges"].([]any)
					for _, badge := range badges {
						bm, ok := badge.(map[string]any)
						if !ok {
							continue
						}
						if tbv, ok := bm["thumbnailBadgeViewModel"].(map[string]any); ok {
							if t, _ := tbv["text"].(string); t != "" {
								duration = t
								break
							}
						}
					}
				}
			}
		}
	}
	return ytVideoItem{
		ID:        id,
		Title:     strings.TrimSpace(title),
		Channel:   channel,
		Views:     views,
		Published: published,
		Duration:  duration,
		ThumbURL:  thumb,
	}, true
}
