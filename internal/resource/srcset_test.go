package resource

import "testing"

func TestSelectSrcsetWidthDescriptors(t *testing.T) {
	srcset := "small.jpg 320w, medium.jpg 640w, large.jpg 1280w, xlarge.jpg 2560w"

	tests := []struct {
		name string
		vw   int
		dpr  float64
		want string
	}{
		{"mobile 1x", 320, 1.0, "small.jpg"},
		{"tablet 1x", 600, 1.0, "medium.jpg"},
		{"desktop 1x", 1280, 1.0, "large.jpg"},
		{"mobile 2x", 320, 2.0, "medium.jpg"},
		{"desktop 2x", 1280, 2.0, "xlarge.jpg"},
		{"exceeds max picks largest", 2000, 2.0, "xlarge.jpg"},
		{"default viewport and dpr", 0, 0, "large.jpg"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectSrcset(srcset, tc.vw, tc.dpr); got != tc.want {
				t.Fatalf("SelectSrcset(%d, %v) = %q, want %q", tc.vw, tc.dpr, got, tc.want)
			}
		})
	}
}

func TestSelectSrcsetDensityDescriptors(t *testing.T) {
	srcset := "icon-1x.png 1x, icon-1.5x.png 1.5x, icon-2x.png 2x"

	tests := []struct {
		dpr  float64
		want string
	}{
		{1.0, "icon-1x.png"},
		{1.25, "icon-1.5x.png"},
		{1.5, "icon-1.5x.png"},
		{2.0, "icon-2x.png"},
		{3.0, "icon-2x.png"},
	}

	for _, tc := range tests {
		if got := SelectSrcset(srcset, 1280, tc.dpr); got != tc.want {
			t.Fatalf("SelectSrcset(dpr=%v) = %q, want %q", tc.dpr, got, tc.want)
		}
	}
}

func TestSelectSrcsetURLsWithCommas(t *testing.T) {
	// CDN transform URLs (Cloudinary / Imgix / NPR style) containing commas.
	srcset := "https://cdn.example.com/image/upload/w_600,q_80,f_auto/photo.jpg 600w, " +
		"https://cdn.example.com/image/upload/w_1200,q_80,f_auto/photo.jpg 1200w, " +
		"https://cdn.example.com/image/upload/w_2000,q_80,f_auto/photo.jpg 2000w"

	if got := SelectSrcset(srcset, 500, 1.0); got != "https://cdn.example.com/image/upload/w_600,q_80,f_auto/photo.jpg" {
		t.Fatalf("vw=500 got %q", got)
	}
	if got := SelectSrcset(srcset, 1000, 1.0); got != "https://cdn.example.com/image/upload/w_1200,q_80,f_auto/photo.jpg" {
		t.Fatalf("vw=1000 got %q", got)
	}
	if got := SelectSrcset(srcset, 1280, 1.0); got != "https://cdn.example.com/image/upload/w_2000,q_80,f_auto/photo.jpg" {
		t.Fatalf("vw=1280 got %q", got)
	}

	// URL with comma and no descriptor followed by a 2x candidate.
	noDesc := "/w_400,q_80/hero.png, /w_800,q_80/hero.png 2x"
	if got := SelectSrcset(noDesc, 1280, 1.0); got != "/w_400,q_80/hero.png" {
		t.Fatalf("noDesc 1x got %q", got)
	}
	if got := SelectSrcset(noDesc, 1280, 2.0); got != "/w_800,q_80/hero.png" {
		t.Fatalf("noDesc 2x got %q", got)
	}
}

func TestSelectSrcsetEdgeCases(t *testing.T) {
	if got := SelectSrcset("", 1280, 1.0); got != "" {
		t.Fatalf("empty srcset = %q", got)
	}
	if got := SelectSrcset("   ,,,  ", 1280, 1.0); got != "" {
		t.Fatalf("blank srcset = %q", got)
	}
	// Invalid descriptor candidate is skipped, valid candidate still selected.
	if got := SelectSrcset("bad.png -100w, good.png 800w", 640, 1.0); got != "good.png" {
		t.Fatalf("got %q, want good.png", got)
	}
	// Single URL without descriptor.
	if got := SelectSrcset("only.png", 1280, 1.0); got != "only.png" {
		t.Fatalf("got %q, want only.png", got)
	}
}
