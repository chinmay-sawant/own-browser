package shell

import (
	"image"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chinmay-sawant/ownframe"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
)

type editor struct {
	value            string
	cursor           int // UTF-8 byte boundary
	active, selected bool
}

func (e *editor) set(s string) {
	e.value = s
	e.cursor = len(s)
	e.selected = false
}

func (e *editor) insert(s string) {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return
	}
	if len(s) > 8192 || (!e.selected && len(s)+len(e.value) > 8192) {
		return
	}
	if e.selected {
		e.set("")
	}
	e.value = e.value[:e.cursor] + s + e.value[e.cursor:]
	e.cursor += len(s)
}

func (e *editor) edit(key ebiten.Key) {
	_, left := utf8.DecodeLastRuneInString(e.value[:e.cursor])
	_, right := utf8.DecodeRuneInString(e.value[e.cursor:])
	switch key {
	case ebiten.KeyArrowLeft:
		if e.selected {
			e.cursor = 0
		} else {
			e.cursor -= left
		}
	case ebiten.KeyArrowRight:
		if e.selected {
			e.cursor = len(e.value)
		} else {
			e.cursor += right
		}
	case ebiten.KeyHome:
		e.cursor = 0
	case ebiten.KeyEnd:
		e.cursor = len(e.value)
	case ebiten.KeyBackspace, ebiten.KeyDelete:
		if e.selected {
			e.set("")
		} else if key == ebiten.KeyBackspace {
			e.value = e.value[:e.cursor-left] + e.value[e.cursor:]
			e.cursor -= left
		} else {
			e.value = e.value[:e.cursor] + e.value[e.cursor+right:]
		}
	}
	e.selected = false
}

func pressed(key ebiten.Key) bool { return inpututil.IsKeyJustPressed(key) }
func repeated(key ebiten.Key) bool {
	n := inpututil.KeyPressDuration(key)
	return n == 1 || (n > 24 && n%3 == 0)
}

func (r *reader) editAddress() {
	r.address.active = true
	r.address.selected = true
	r.focused = -1
}

func (r *reader) blur() {
	if r.address.active {
		if e, ok := r.history.Current(); ok {
			r.address.set(e.URL.String())
		}
		r.address.active = false
	}
}

func (r *reader) tab(reverse bool) {
	if len(r.links) == 0 {
		r.editAddress()
		return
	}
	i := r.focused + 1
	if reverse {
		i = r.focused - 1
		if r.focused < 0 {
			i = len(r.links) - 1
		}
	}
	if i < 0 || i >= len(r.links) {
		r.editAddress()
		return
	}
	r.blur()
	r.focused = i
	l := r.links[i]
	if !l.fixed {
		top := 0
		for _, fill := range r.fixedFills {
			if fill.Min.Y <= 0 && fill.Max.Y < r.height && fill.Min.X < l.bounds.Max.X && fill.Max.X > l.bounds.Min.X {
				top = max(top, fill.Max.Y)
			}
		}
		if l.bounds.Min.Y < r.scroll+top {
			r.setScroll(l.bounds.Min.Y - top - 12)
		}
		if l.bounds.Max.Y > r.scroll+r.height {
			r.setScroll(l.bounds.Max.Y - r.height + 12)
		}
	}
}

func (r *reader) keyboard() {
	ctrl := ebiten.IsKeyPressed(ebiten.KeyControl) || ebiten.IsKeyPressed(ebiten.KeyMeta)
	alt := ebiten.IsKeyPressed(ebiten.KeyAlt)
	if r.address.active && !ctrl && !alt {
		if chars := ebiten.AppendInputChars(nil); len(chars) > 0 {
			r.address.insert(string(chars))
		}
	}
	switch {
	case ctrl && pressed(ebiten.KeyL):
		r.editAddress()
	case alt && pressed(ebiten.KeyArrowLeft):
		r.command(back)
	case alt && pressed(ebiten.KeyArrowRight):
		r.command(forward)
	case alt && pressed(ebiten.KeyHome):
		r.command(home)
	case ctrl && pressed(ebiten.KeyR) || pressed(ebiten.KeyF5):
		r.command(reload)
	case pressed(ebiten.KeyF12) || (ctrl && ebiten.IsKeyPressed(ebiten.KeyShift) && pressed(ebiten.KeyI)):
		r.toggleDevTools()
	case pressed(ebiten.KeyEscape):
		r.history.Stop()
		r.message = ""
		r.blur()
		r.focused = -1
	case pressed(ebiten.KeyTab):
		r.tab(ebiten.IsKeyPressed(ebiten.KeyShift))
	case pressed(ebiten.KeyEnter) || pressed(ebiten.KeyNumpadEnter):
		if r.address.active {
			r.submit(r.address.value)
		} else if r.focused >= 0 {
			r.follow(r.links[r.focused].href)
		}
	case r.address.active:
		e := &r.address
		if ctrl {
			switch {
			case pressed(ebiten.KeyA):
				e.selected = true
			case pressed(ebiten.KeyV):
				if value, err := ownframe.Read(); err == nil {
					e.insert(strings.TrimSpace(value))
				} else {
					r.message = "Clipboard unavailable"
				}
			case pressed(ebiten.KeyC) && e.selected:
				if err := ownframe.Write(e.value); err != nil {
					r.message = "Clipboard unavailable"
				}
			}
			return
		}
		for _, k := range []ebiten.Key{ebiten.KeyArrowLeft, ebiten.KeyArrowRight, ebiten.KeyHome, ebiten.KeyEnd, ebiten.KeyBackspace, ebiten.KeyDelete} {
			if repeated(k) {
				e.edit(k)
			}
		}
	case repeated(ebiten.KeyArrowDown):
		r.setScroll(r.scroll + 36)
	case repeated(ebiten.KeyArrowUp):
		r.setScroll(r.scroll - 36)
	case repeated(ebiten.KeyPageDown) || pressed(ebiten.KeySpace):
		r.setScroll(r.scroll + r.height - 36)
	case repeated(ebiten.KeyPageUp):
		r.setScroll(r.scroll - r.height + 36)
	case pressed(ebiten.KeyHome):
		r.setScroll(0)
	case pressed(ebiten.KeyEnd):
		r.setScroll(1 << 30)
	}
}

type action int

const (
	none action = iota
	home
	back
	forward
	reload
	address
	goButton
)

func toolbarButton(x, y, width int) action {
	if y < 8 || y >= 44 || x < 10 || x >= width-10 {
		return none
	}
	switch {
	case x < 46:
		return home
	case x < 82:
		return back
	case x < 118:
		return forward
	case x < 154:
		return reload
	case x >= width-52:
		return goButton
	case x >= 162:
		return address
	}
	return none
}

func (r *reader) command(a action) {
	if a == address {
		r.editAddress()
		return
	}
	if a == goButton {
		r.submit(r.address.value)
		return
	}
	r.blur()
	switch a {
	case home:
		r.submit(homeURL)
	case back:
		r.move(-1)
	case forward:
		r.move(1)
	case reload:
		if r.history.Pending() {
			r.history.Stop()
			r.message = ""
			return
		}
		if e, ok := r.history.Current(); ok {
			r.open(e.URL, e.Embedded, true)
		}
	}
}

func (r *reader) click(x, y int) {
	cw := r.chromeWidth()
	if y < barHeight {
		if hitDevButton(x, y, cw) {
			r.toggleDevTools()
			return
		}
		if i := bookmarkAt(x, y, cw); i >= 0 {
			r.submit(bookmarks[i].URL)
			return
		}
		r.command(toolbarButton(x, y, cw))
		return
	}
	if r.clickDevTools(x, y) {
		return
	}
	r.blur()
	r.focused = r.linkAt(image.Pt(x, y-barHeight))
	if r.focused >= 0 {
		r.follow(r.links[r.focused].href)
	}
}
