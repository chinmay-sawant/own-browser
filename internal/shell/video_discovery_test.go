package shell

import (
	"net/url"
	"strings"
	"testing"

	"github.com/chinmay-sawant/own-browser/internal/resource"
)

func TestVideoDiscoveryDirectSrcAndAttributes(t *testing.T) {
	const doc = `<html><body>
<video src="clip.mp4" poster="thumb.jpg" controls autoplay loop muted width="640" height="360"></video>
</body></html>`
	pageURL, _ := url.Parse("https://media.example/watch/page.html")
	entry, _, err := staticDocument(resource.Response{URL: pageURL, Status: 200, Body: doc}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Videos) != 1 {
		t.Fatalf("discovered %d videos, want 1", len(entry.Videos))
	}
	v := entry.Videos[0]
	if v.ID != "ob-video-0" {
		t.Errorf("ID = %q, want %q", v.ID, "ob-video-0")
	}
	if v.Index != 0 {
		t.Errorf("Index = %d, want 0", v.Index)
	}
	if v.SrcURL != "https://media.example/watch/clip.mp4" {
		t.Errorf("SrcURL = %q, want %q", v.SrcURL, "https://media.example/watch/clip.mp4")
	}
	if v.PosterURL != "https://media.example/watch/thumb.jpg" {
		t.Errorf("PosterURL = %q, want %q", v.PosterURL, "https://media.example/watch/thumb.jpg")
	}
	if v.Width != 640 || v.Height != 360 {
		t.Errorf("dimensions = %dx%d, want 640x360", v.Width, v.Height)
	}
	if !v.Controls || !v.Autoplay || !v.Loop || !v.Muted {
		t.Errorf("flags = controls:%v autoplay:%v loop:%v muted:%v, want all true", v.Controls, v.Autoplay, v.Loop, v.Muted)
	}

	for _, want := range []string{
		`class="ob-video-wrap"`,
		`id="ob-video-wrap-0"`,
		`class="ob-video-frame"`,
		`id="ob-video-img-0"`,
		`src="ob-video-0"`,
		`alt="Video"`,
		`style="width: 640px; height: 360px;"`,
		`class="ob-video-bar"`,
		`id="ob-video-toggle-0"`,
		`id="ob-video-time-0"`,
		`id="ob-video-back-0"`,
		`id="ob-video-fwd-0"`,
		`id="ob-video-mute-0"`,
		`type="button"`,
	} {
		if !strings.Contains(entry.BaseHTML, want) {
			t.Errorf("rendered HTML missing %q:\n%s", want, entry.BaseHTML)
		}
	}
	if strings.Contains(entry.BaseHTML, "<video") {
		t.Errorf("rendered HTML should not contain raw <video> tag:\n%s", entry.BaseHTML)
	}
	if strings.Contains(entry.BaseHTML, "page-ob-video-") {
		t.Errorf("stripActive unexpectedly renamed widget IDs:\n%s", entry.BaseHTML)
	}
}

func TestVideoDiscoverySourceChildren(t *testing.T) {
	const doc = `<html><body>
<video controls>
  <source src="clip.webm" type="video/webm">
  <source src="clip.mp4" type="video/mp4">
</video>
<video controls>
  <source src="clip.ogv" type="video/ogg">
  <source src="fallback.mov">
</video>
</body></html>`
	pageURL, _ := url.Parse("https://media.example/videos/index.html")
	entry, _, err := staticDocument(resource.Response{URL: pageURL, Status: 200, Body: doc}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Videos) != 2 {
		t.Fatalf("discovered %d videos, want 2", len(entry.Videos))
	}
	if entry.Videos[0].SrcURL != "https://media.example/videos/clip.mp4" {
		t.Errorf("video[0].SrcURL = %q, want mp4 source", entry.Videos[0].SrcURL)
	}
	if entry.Videos[0].Width != 0 || entry.Videos[0].Height != 0 {
		t.Errorf("video[0] dimensions = %dx%d, want 0x0", entry.Videos[0].Width, entry.Videos[0].Height)
	}
	if entry.Videos[1].ID != "ob-video-1" || entry.Videos[1].Index != 1 {
		t.Errorf("video[1] ID/Index = %q/%d, want ob-video-1/1", entry.Videos[1].ID, entry.Videos[1].Index)
	}
	if entry.Videos[1].SrcURL != "https://media.example/videos/clip.ogv" {
		t.Errorf("video[1].SrcURL = %q, want first fallback source", entry.Videos[1].SrcURL)
	}
	if strings.Contains(entry.BaseHTML, `id="ob-video-img-0" src="ob-video-0" alt="Video" style=`) {
		t.Errorf("video without explicit width/height should not have inline style:\n%s", entry.BaseHTML)
	}
	for _, want := range []string{
		`id="ob-video-img-0"`,
		`src="ob-video-0"`,
		`id="ob-video-img-1"`,
		`src="ob-video-1"`,
		`id="ob-video-toggle-1"`,
		`id="ob-video-time-1"`,
	} {
		if !strings.Contains(entry.BaseHTML, want) {
			t.Errorf("rendered HTML missing %q:\n%s", want, entry.BaseHTML)
		}
	}
}

func TestVideoDiscoveryResolvesAgainstBase(t *testing.T) {
	const doc = `<html>
<head><base href="https://cdn.example/assets/"></head>
<body>
<video src="trailer.mp4" poster="posters/trailer.png" controls></video>
</body></html>`
	pageURL, _ := url.Parse("https://site.example/page")
	entry, _, err := staticDocument(resource.Response{URL: pageURL, Status: 200, Body: doc}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Videos) != 1 {
		t.Fatalf("discovered %d videos, want 1", len(entry.Videos))
	}
	if entry.Videos[0].SrcURL != "https://cdn.example/assets/trailer.mp4" {
		t.Errorf("SrcURL = %q, want resolved against <base>", entry.Videos[0].SrcURL)
	}
	if entry.Videos[0].PosterURL != "https://cdn.example/assets/posters/trailer.png" {
		t.Errorf("PosterURL = %q, want resolved against <base>", entry.Videos[0].PosterURL)
	}
}

func TestVideoDiscoverySanitizesUntrustedSchemesAndSpoofedIDs(t *testing.T) {
	const doc = `<html><body>
<div id="ob-video-spoof">fake</div>
<template><video src="https://media.example/ignored.mp4" controls></video></template>
<video src="javascript:alert(1)" poster="file:///etc/passwd"></video>
</body></html>`
	pageURL, _ := url.Parse("https://media.example/page")
	entry, _, err := staticDocument(resource.Response{URL: pageURL, Status: 200, Body: doc}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Videos) != 1 {
		t.Fatalf("discovered %d videos, want 1 (template video should be ignored)", len(entry.Videos))
	}
	if entry.Videos[0].SrcURL != "" {
		t.Errorf("javascript: src should be rejected, got %q", entry.Videos[0].SrcURL)
	}
	if entry.Videos[0].PosterURL != "" {
		t.Errorf("file: poster should be rejected, got %q", entry.Videos[0].PosterURL)
	}
	if !strings.Contains(entry.BaseHTML, `id="page-ob-video-spoof"`) {
		t.Errorf("page-authored ob-video-* id should still be prefixed with page-:\n%s", entry.BaseHTML)
	}
	if strings.Contains(entry.BaseHTML, `class="ob-video-bar"`) {
		t.Errorf("video without controls and without valid SrcURL should omit control bar:\n%s", entry.BaseHTML)
	}
}
