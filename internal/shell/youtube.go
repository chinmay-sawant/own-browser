package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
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

	view := YoutubeView{
		PageTitle: pageTitle,
		Query:     query,
		AtHome:    query == "" && watch.VideoID == "",
		Watching:  watch.VideoID != "",
		HasVideos: len(videos) > 0,
		Explore:   fallback,
	}
	for _, topic := range []string{"Music", "Programming", "Science", "Gaming", "News", "Documentaries"} {
		view.AddTopic(ytTopic{
			Name:   topic,
			Href:   "https://www.youtube.com/results?search_query=" + url.QueryEscape(topic),
			Active: strings.EqualFold(query, topic),
		})
	}
	for _, v := range videos {
		view.AddVideo(ytCard{
			Href:     "https://www.youtube.com/watch?v=" + url.QueryEscape(v.ID),
			ThumbURL: v.ThumbURL,
			Title:    v.Title,
			Channel:  v.Channel,
			Stats:    joinStats(v.Views, v.Published, v.Duration),
		})
	}
	view.NudgeTitle = cmp.Or(nudge.Title, "Try searching to get started")
	view.NudgeSubtitle = cmp.Or(nudge.Subtitle, "Search for videos above or choose a topic to browse.")
	if view.Watching {
		view.HasPlayer = watch.PlayerScriptURL != "" && watch.PlayerResponseJSON != ""
		view.HasQualities = len(watch.Qualities) > 0
		for _, height := range watch.Qualities {
			view.AddHeight(ytQuality{Height: height})
		}
		view.ThumbURL, view.ThumbAlt = watch.ThumbURL, watch.Title
		view.Title = cmp.Or(watch.Title, "Video "+watch.VideoID)
		view.Channel = watch.Channel
		view.Details = joinStats(watch.Views, watch.Date, watch.Duration)
		view.Description = watch.Description
		if len(view.Description) > 1200 {
			view.Description = view.Description[:1200] + "…"
		}
	}
	if view.HasPlayer {
		view.ConfigJSON = safeInlineScriptJSON(cmp.Or(watch.YTCfgJSON, "{}"))
		view.PlayerResponseJSON = safeInlineScriptJSON(watch.PlayerResponseJSON)
		view.PlayerURL = watch.PlayerScriptURL
		view.PlayerURLJS = strconv.Quote(watch.PlayerScriptURL)
		view.Start = youTubeStart(u)
	}
	return view.RenderString(), true
}

// joinStats joins the values YouTube supplied, skipping the missing ones.
func joinStats(values ...string) string {
	return strings.Join(slices.DeleteFunc(values, func(s string) bool { return s == "" }), " • ")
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
