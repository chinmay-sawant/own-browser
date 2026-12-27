package navigation

// VideoSpec describes an HTML5 <video> element discovered in a document.
type VideoSpec struct {
	ID        string // image slot ID, e.g. "ob-video-0"
	Index     int
	SrcURL    string
	PosterURL string
	Width     int
	Height    int
	Controls  bool
	Autoplay  bool
	Loop      bool
	Muted     bool
}
