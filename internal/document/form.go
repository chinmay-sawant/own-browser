package document

import (
	"net/url"
	"strings"
)

type Field struct{ Name, Value string }

func (n *Node) Form() *Node {
	for ; n != nil; n = n.Parent() {
		if n.Tag() == "form" {
			return n
		}
	}
	return nil
}

func (n *Node) SubmitButton() bool {
	typ, _ := n.GetAttribute("type")
	return (n.Tag() == "button" && typ == "") || ((n.Tag() == "input" || n.Tag() == "button") && strings.EqualFold(typ, "submit"))
}

func (n *Node) DefaultSubmitter() *Node {
	controls, _ := n.QuerySelectorAll("button,input")
	for _, c := range controls {
		if c.SubmitButton() {
			return c
		}
	}
	return nil
}

func (n *Node) Options() []*Node {
	options, _ := n.QuerySelectorAll("option")
	return options
}

func (n *Node) Value() string {
	value, ok := n.GetAttribute("value")
	switch n.Tag() {
	case "option", "textarea":
		if !ok {
			return n.TextContent()
		}
	case "input":
		typ, _ := n.GetAttribute("type")
		if !ok && (strings.EqualFold(typ, "checkbox") || strings.EqualFold(typ, "radio")) {
			return "on"
		}
	case "select":
		for _, opt := range n.Options() {
			if opt.Selected() {
				return opt.Value()
			}
		}
		return ""
	}
	return value
}

func (n *Node) Selected() bool {
	if n.HasAttribute("selected") {
		return true
	}
	parent := n.Parent()
	if parent == nil || parent.Tag() != "select" || parent.HasAttribute("multiple") {
		return false
	}
	options := parent.Options()
	if len(options) == 0 || options[0] != n {
		return false
	}
	for _, o := range options {
		if o.HasAttribute("selected") {
			return false
		}
	}
	return true
}

func (n *Node) SetFlag(key string, value bool) {
	if value && key == "selected" && n.Tag() == "option" {
		if parent := n.Parent(); parent != nil && parent.Tag() == "select" && !parent.HasAttribute("multiple") {
			for _, opt := range parent.Options() {
				if opt != n {
					opt.RemoveAttribute("selected")
				}
			}
		}
	}
	if value && key == "checked" && n.Tag() == "input" {
		typ, _ := n.GetAttribute("type")
		name, _ := n.GetAttribute("name")
		if strings.EqualFold(typ, "radio") && name != "" {
			group := n.Form()
			root := group
			if root == nil {
				root = n.OwnerDocument().Root()
			}
			inputs, _ := root.QuerySelectorAll("input")
			for _, other := range inputs {
				otherType, _ := other.GetAttribute("type")
				otherName, _ := other.GetAttribute("name")
				if other != n && strings.EqualFold(otherType, "radio") && name == otherName && other.Form() == group {
					other.RemoveAttribute("checked")
				}
			}
		}
	}
	if value {
		if !n.HasAttribute(key) {
			n.SetAttribute(key, "")
		}
	} else {
		n.RemoveAttribute(key)
	}
}

func (n *Node) SetValue(value string) {
	if n.Tag() == "select" {
		matched := false
		for _, o := range n.Options() {
			selectThis := !matched && o.Value() == value
			o.SetFlag("selected", selectThis)
			matched = matched || selectThis
		}
	} else if n.Tag() == "textarea" {
		n.SetTextContent(value)
	} else {
		n.SetAttribute("value", value)
	}
}

// Fields preserves document order and repeated names for both FormData and
// native submissions. Only the button which submitted contributes its value.
func (n *Node) Fields(submitter *Node) []Field {
	controls, _ := n.QuerySelectorAll("input, textarea, select, button")
	var fields []Field
	for _, c := range controls {
		name, _ := c.GetAttribute("name")
		if name == "" || c.HasAttribute("disabled") || c.Form() != n {
			continue
		}
		typ, _ := c.GetAttribute("type")
		switch strings.ToLower(typ) {
		case "checkbox", "radio":
			if !c.HasAttribute("checked") {
				continue
			}
		case "button", "reset", "file", "image":
			continue
		}
		if c.SubmitButton() && c != submitter {
			continue
		}
		if c.Tag() == "select" {
			for _, opt := range c.Options() {
				if opt.Selected() && !opt.HasAttribute("disabled") {
					fields = append(fields, Field{name, opt.Value()})
				}
			}
		} else {
			fields = append(fields, Field{name, c.Value()})
		}
	}
	return fields
}

var formEscapes = strings.NewReplacer("~", "%7E", "%2A", "*")

func (n *Node) EncodeForm(submitter *Node) string {
	var pairs []string
	for _, f := range n.Fields(submitter) {
		pairs = append(pairs, url.QueryEscape(f.Name)+"="+url.QueryEscape(f.Value))
	}
	return formEscapes.Replace(strings.Join(pairs, "&"))
}
