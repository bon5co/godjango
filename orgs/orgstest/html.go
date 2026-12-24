package orgstest

import (
	"html"
	"strings"
)

// Node is one element, or a run of text when Tag is empty, of a parsed page.
// The parser is deliberately small: the framework's pages are produced by
// templ and are well formed, so it handles tags, attributes, entities, void
// elements, comments and raw script text, and nothing a browser would repair.
type Node struct {
	Tag      string
	Attrs    map[string]string
	Children []*Node
	Parent   *Node
	// Data is the text of a text node.
	Data string
}

var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "source": true,
	"track": true, "wbr": true,
}

var rawTextElements = map[string]bool{"script": true, "style": true}

// textElements hold text and entities but no elements.
var textElements = map[string]bool{"textarea": true, "title": true}

// Attr returns an attribute's value, or "" when it is absent.
func (node *Node) Attr(name string) string {
	if node == nil {
		return ""
	}
	return node.Attrs[name]
}

// Text returns the text under the node with runs of whitespace collapsed to
// single spaces.
func (node *Node) Text() string {
	if node == nil {
		return ""
	}
	var builder strings.Builder
	var walk func(*Node)
	walk = func(current *Node) {
		if current.Tag == "" {
			builder.WriteString(current.Data)
			builder.WriteByte(' ')
			return
		}
		if rawTextElements[current.Tag] {
			return
		}
		for _, child := range current.Children {
			walk(child)
		}
		// Block boundaries must not glue words together: <li>a</li><li>b</li>.
		builder.WriteByte(' ')
	}
	walk(node)
	return strings.Join(strings.Fields(builder.String()), " ")
}

// Find returns every descendant element, in document order, for which match
// is true.
func (node *Node) Find(match func(*Node) bool) []*Node {
	var found []*Node
	var walk func(*Node)
	walk = func(current *Node) {
		for _, child := range current.Children {
			if child.Tag == "" {
				continue
			}
			if match(child) {
				found = append(found, child)
			}
			walk(child)
		}
	}
	if node != nil {
		walk(node)
	}
	return found
}

// FindTag returns every descendant element with the tag name.
func (node *Node) FindTag(tag string) []*Node {
	return node.Find(func(candidate *Node) bool { return candidate.Tag == tag })
}

// First returns the first descendant element with the tag name, or nil.
func (node *Node) First(tag string) *Node {
	found := node.FindTag(tag)
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

func parseHTML(source string) *Node {
	root := &Node{Tag: "#document"}
	current := root
	position := 0
	appendText := func(text string) {
		if text == "" {
			return
		}
		current.Children = append(current.Children, &Node{Data: html.UnescapeString(text), Parent: current})
	}
	for position < len(source) {
		next := strings.IndexByte(source[position:], '<')
		if next < 0 {
			appendText(source[position:])
			break
		}
		appendText(source[position : position+next])
		position += next
		switch {
		case strings.HasPrefix(source[position:], "<!--"):
			end := strings.Index(source[position:], "-->")
			if end < 0 {
				return root
			}
			position += end + len("-->")
		case strings.HasPrefix(source[position:], "<!"), strings.HasPrefix(source[position:], "<?"):
			end := strings.IndexByte(source[position:], '>')
			if end < 0 {
				return root
			}
			position += end + 1
		case strings.HasPrefix(source[position:], "</"):
			end := strings.IndexByte(source[position:], '>')
			if end < 0 {
				return root
			}
			name := strings.ToLower(strings.TrimSpace(source[position+2 : position+end]))
			position += end + 1
			for candidate := current; candidate != nil; candidate = candidate.Parent {
				if candidate.Tag == name {
					current = candidate.Parent
					break
				}
			}
		default:
			element, length, selfClosing := parseStartTag(source[position:])
			if element == nil {
				appendText("<")
				position++
				continue
			}
			position += length
			element.Parent = current
			current.Children = append(current.Children, element)
			if voidElements[element.Tag] || selfClosing {
				continue
			}
			if rawTextElements[element.Tag] || textElements[element.Tag] {
				end := indexFold(source[position:], "</"+element.Tag)
				if end < 0 {
					return root
				}
				data := source[position : position+end]
				if textElements[element.Tag] {
					if element.Tag == "textarea" {
						// A line break right after the start tag is not part
						// of the text.
						data = strings.TrimPrefix(strings.TrimPrefix(data, "\r"), "\n")
					}
					data = html.UnescapeString(data)
				}
				element.Children = append(element.Children, &Node{Data: data, Parent: element})
				position += end
				close := strings.IndexByte(source[position:], '>')
				if close < 0 {
					return root
				}
				position += close + 1
				continue
			}
			current = element
		}
	}
	return root
}

// indexFold is strings.Index without regard to case, with an offset into text
// as it is.
func indexFold(text, part string) int {
	for index := 0; index+len(part) <= len(text); index++ {
		if strings.EqualFold(text[index:index+len(part)], part) {
			return index
		}
	}
	return -1
}

// parseStartTag parses "<name attr=value ...>" at the start of source and
// returns the element, how many bytes it consumed, and whether it was written
// self-closing.
func parseStartTag(source string) (*Node, int, bool) {
	position := 1
	start := position
	for position < len(source) && !strings.ContainsRune(" \t\r\n/>", rune(source[position])) {
		position++
	}
	if position == start || position >= len(source) {
		return nil, 0, false
	}
	element := &Node{Tag: strings.ToLower(source[start:position]), Attrs: map[string]string{}}
	selfClosing := false
	for position < len(source) {
		for position < len(source) && strings.ContainsRune(" \t\r\n", rune(source[position])) {
			position++
		}
		if position >= len(source) {
			return nil, 0, false
		}
		switch source[position] {
		case '>':
			return element, position + 1, selfClosing
		case '/':
			selfClosing = true
			position++
			continue
		}
		selfClosing = false
		nameStart := position
		for position < len(source) && !strings.ContainsRune(" \t\r\n=/>", rune(source[position])) {
			position++
		}
		name := strings.ToLower(source[nameStart:position])
		value := ""
		for position < len(source) && strings.ContainsRune(" \t\r\n", rune(source[position])) {
			position++
		}
		if position < len(source) && source[position] == '=' {
			position++
			for position < len(source) && strings.ContainsRune(" \t\r\n", rune(source[position])) {
				position++
			}
			if position < len(source) && (source[position] == '"' || source[position] == '\'') {
				quote := source[position]
				end := strings.IndexByte(source[position+1:], quote)
				if end < 0 {
					return nil, 0, false
				}
				value = source[position+1 : position+1+end]
				position += end + 2
			} else {
				valueStart := position
				for position < len(source) && !strings.ContainsRune(" \t\r\n>", rune(source[position])) {
					position++
				}
				value = source[valueStart:position]
			}
		}
		if name != "" {
			element.Attrs[name] = html.UnescapeString(value)
		}
	}
	return nil, 0, false
}
