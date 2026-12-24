package orgstest

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// readForm reads a form the way a browser builds the data it submits.
func readForm(element *Node) Form {
	form := Form{
		Action: element.Attr("action"),
		Method: strings.ToLower(element.Attr("method")),
		Values: url.Values{},
	}
	controls := element.Find(func(node *Node) bool {
		switch node.Tag {
		case "input", "select", "textarea", "button":
			return true
		}
		return false
	})
	checked := checkedRadios(controls)
	submitted := false
	for _, control := range controls {
		name, kind := control.Attr("name"), controlKind(control)
		if name != "" && control.Tag == "input" && kind != "hidden" {
			form.Fields = append(form.Fields, name)
		}
		if control.disabled() {
			continue
		}
		switch kind {
		case "submit", "image":
			// The first submit button is the one a form is submitted with.
			if submitted {
				continue
			}
			submitted = true
		case "button", "reset":
			continue
		}
		if name == "" {
			continue
		}
		switch {
		case control.Tag == "select":
			for _, value := range selectedValues(control) {
				form.Values.Add(name, value)
			}
		case control.Tag == "textarea":
			form.Values.Add(name, crlf(control.data()))
		case kind == "checkbox", kind == "radio" && checked[name] == control:
			if control.has("checked") {
				value := "on"
				if control.has("value") {
					value = control.Attr("value")
				}
				form.Values.Add(name, value)
			}
		case kind == "radio":
		case kind == "file":
			// No file is chosen.
			form.Values.Add(name, "")
		default:
			form.Values.Add(name, control.Attr("value"))
		}
	}
	if button := element.First("button"); button != nil {
		form.Submit = button.Text()
	}
	return form
}

// controlKind is the type of an input or a button; a select and a textarea
// have none.
func controlKind(control *Node) string {
	kind := strings.ToLower(control.Attr("type"))
	switch control.Tag {
	case "input":
		return kind
	case "button":
		if kind == "button" || kind == "reset" {
			return kind
		}
		return "submit"
	}
	return ""
}

// checkedRadios is the checked radio button of each name: the last one marked,
// as each takes the mark from those before it.
func checkedRadios(controls []*Node) map[string]*Node {
	checked := map[string]*Node{}
	for _, control := range controls {
		if control.Tag == "input" && controlKind(control) == "radio" && control.has("checked") {
			checked[control.Attr("name")] = control
		}
	}
	return checked
}

// selectedValues are the values a select sends.
func selectedValues(control *Node) []string {
	options := control.FindTag("option")
	var selected []*Node
	for _, option := range options {
		if option.has("selected") {
			selected = append(selected, option)
		}
	}
	if !control.has("multiple") {
		switch size, _ := strconv.Atoi(control.Attr("size")); {
		case len(selected) > 0:
			selected = selected[len(selected)-1:]
		case size <= 1:
			// Without a mark the first option that can be chosen is selected.
			if first := slices.IndexFunc(options, func(option *Node) bool { return !option.disabled() }); first >= 0 {
				selected = options[first : first+1]
			}
		}
	}
	var values []string
	for _, option := range selected {
		if option.disabled() {
			continue
		}
		value := strings.Join(strings.FieldsFunc(option.data(), isHTMLSpace), " ")
		if option.has("value") {
			value = option.Attr("value")
		}
		values = append(values, value)
	}
	return values
}

func isHTMLSpace(character rune) bool { return strings.ContainsRune(" \t\n\f\r", character) }

// has reports whether the element has the attribute, whatever its value.
func (node *Node) has(name string) bool {
	_, ok := node.Attrs[name]
	return ok
}

// disabled reports whether a control or an option is disabled: by itself, by
// its option group, or by a fieldset around it, outside the first legend of
// which everything is.
func (node *Node) disabled() bool {
	if node.has("disabled") {
		return true
	}
	for child, parent := node, node.Parent; parent != nil; child, parent = parent, parent.Parent {
		if !parent.has("disabled") {
			continue
		}
		switch parent.Tag {
		case "optgroup":
			if node.Tag == "option" {
				return true
			}
		case "fieldset":
			legend := slices.IndexFunc(parent.Children, func(candidate *Node) bool { return candidate.Tag == "legend" })
			if legend < 0 || parent.Children[legend] != child {
				return true
			}
		}
	}
	return false
}

// data is the text under a node as it is written.
func (node *Node) data() string {
	if node.Tag == "" {
		return node.Data
	}
	var text strings.Builder
	for _, child := range node.Children {
		text.WriteString(child.data())
	}
	return text.String()
}

// crlf ends every line with CR LF, as a submitted textarea does.
func crlf(text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.ReplaceAll(text, "\n", "\r\n")
}
