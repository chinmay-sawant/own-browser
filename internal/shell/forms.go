package shell

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/chinmay-sawant/own-browser/internal/navigation"
	"golang.org/x/net/html"
)

// maxFormFields bounds the controls kept for one page.
const maxFormFields = 500

// documentSeq keeps control ids unique across documents. The renderer keeps
// typed text by id, so a reused id would carry it over to another page.
var documentSeq atomic.Uint64

type pageForms struct {
	keep    map[*html.Node]bool
	forms   []navigation.Form
	actions []string
}

// markForms records each form's controls and renames their ids. It runs before
// the document is cleaned, while the form attributes are still there.
func markForms(doc *html.Node) pageForms {
	p := pageForms{keep: map[*html.Node]bool{}}
	prefix := "obf" + strconv.FormatUint(documentSeq.Add(1), 10) + "-"
	renamed := map[string]string{}
	var labels []*html.Node
	count := 0
	var walk func(n *html.Node, form int)
	walk = func(n *html.Node, form int) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "label":
				labels = append(labels, n)
			case "form":
				method := strings.ToLower(attrValue(n, "method"))
				if form < 0 && method != "dialog" {
					if method != "post" {
						method = "get"
					}
					form = len(p.forms)
					p.forms = append(p.forms, navigation.Form{Method: method})
					p.actions = append(p.actions, strings.TrimSpace(attrValue(n, "action")))
				}
			case "input", "textarea", "select", "button":
				field, ok := formField(n)
				// Sites open menus with a checkbox or radio outside any form and
				// CSS :checked, so those stay too. They are never submitted.
				if form < 0 && n.Data == "input" && (field.Type == "checkbox" || field.Type == "radio") && count < maxFormFields {
					count++
					id := prefix + strconv.Itoa(count)
					if old := attrValue(n, "id"); old != "" {
						renamed[old] = id
					}
					setAttribute(n, "id", id)
					p.keep[n] = true
				}
				if form >= 0 && ok && count < maxFormFields {
					count++
					field.ID = prefix + strconv.Itoa(count)
					if old := attrValue(n, "id"); old != "" {
						renamed[old] = field.ID
					}
					setAttribute(n, "id", field.ID)
					p.forms[form].Fields = append(p.forms[form].Fields, field)
					if field.Type != "hidden" {
						p.keep[n] = true
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, form)
		}
	}
	walk(doc, -1)
	for _, label := range labels {
		if id, ok := renamed[attrValue(label, "for")]; ok {
			setAttribute(label, "for", id)
		}
	}
	return p
}

// formField describes a control the browser supports. File and image inputs
// are left out, so a page cannot open the file picker.
func formField(n *html.Node) (navigation.FormField, bool) {
	f := navigation.FormField{Name: attrValue(n, "name"), Value: attrValue(n, "value"), Type: strings.ToLower(attrValue(n, "type"))}
	f.Checked = hasAttribute(n, "checked")
	f.Disabled = hasAttribute(n, "disabled")
	switch n.Data {
	case "textarea", "select":
		f.Type = n.Data
	case "button":
		if f.Type == "" {
			f.Type = "submit"
		}
	case "input":
		switch f.Type {
		case "":
			f.Type = "text"
		case "text", "search", "email", "password", "tel", "url", "number", "hidden", "submit", "button":
		case "checkbox", "radio":
			if !hasAttribute(n, "value") {
				f.Value = "on"
			}
		default:
			return f, false
		}
	}
	return f, true
}

// resolve turns the recorded actions into addresses. A form whose action is
// not an HTTP address cannot be submitted.
func (p pageForms) resolve(base, page *url.URL) []navigation.Form {
	for i, raw := range p.actions {
		if raw == "" {
			p.forms[i].Action = page
		} else if u, err := navigation.Resolve(base, raw); err == nil {
			p.forms[i].Action = u
		}
	}
	return p.forms
}

func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttribute(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func setAttribute(n *html.Node, key, value string) {
	for i := range n.Attr {
		if n.Attr[i].Key == key {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: value})
}

// formAt finds the form and field that hold the control id.
func formAt(forms []navigation.Form, id string) (navigation.Form, navigation.FormField, bool) {
	for _, f := range forms {
		for _, field := range f.Fields {
			if id != "" && field.ID == id {
				return f, field, true
			}
		}
	}
	return navigation.Form{}, navigation.FormField{}, false
}

// encodeForm writes the successful controls in document order. value and
// checked read what the user has entered.
func encodeForm(f navigation.Form, submitter string, value func(string) string, checked func(string) bool) string {
	var out []string
	for _, field := range f.Fields {
		if field.Name == "" || field.Disabled {
			continue
		}
		v := field.Value
		switch field.Type {
		case "submit", "button":
			if field.ID != submitter {
				continue
			}
		case "checkbox", "radio":
			if !checked(field.ID) {
				continue
			}
		case "hidden":
		default:
			v = value(field.ID)
		}
		out = append(out, url.QueryEscape(field.Name)+"="+url.QueryEscape(v))
	}
	return strings.Join(out, "&")
}

// defaultSubmitter is the button that pressing Enter in a field stands for.
func defaultSubmitter(f navigation.Form) string {
	for _, field := range f.Fields {
		if field.Type == "submit" && !field.Disabled {
			return field.ID
		}
	}
	return ""
}

func (h *browserHost) submitForm(ctx context.Context, f navigation.Form, submitter string) {
	current, ok := h.history.Current()
	if !ok || f.Action == nil {
		h.message = "this form cannot be submitted"
		h.syncChrome(ctx)
		return
	}
	if current.CSP != nil && !current.CSP.AllowFormAction(current.URL, f.Action) {
		h.message = "Form submission blocked by Content-Security-Policy"
		h.syncChrome(ctx)
		return
	}
	if current.URL.Scheme == "https" && f.Action.Scheme != "https" {
		h.message = "blocked: this form would send your input without encryption"
		h.syncChrome(ctx)
		return
	}
	data := encodeForm(f, submitter, h.page.Form().FormValue, h.page.Form().FormChecked)
	target := *f.Action
	h.initiator = current.URL
	if f.Method == "post" {
		h.post = &data
	} else {
		target.RawQuery = data
	}
	h.open(&target, false, false)
	h.initiator, h.post = nil, nil
}
