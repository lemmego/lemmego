package translate

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// htmlDoc is a parsed fragment and the runs of words in it to translate.
type htmlDoc struct {
	root *html.Node
	runs []*run
}

// run is a stretch of inline content inside one block: the sibling nodes it
// spans, the string the model gets for it, and the original element behind
// each placeholder.
type run struct {
	parent      *html.Node
	nodes       []*html.Node
	text        string // with placeholders, trimmed
	plain       string // the visible words alone, for keptTokens
	lead, trail string // whitespace trimmed off text
	tags        map[int]tag
	elements    map[int]*html.Node
}

// inline elements wrap words and become <n>…</n>; their words are
// translated.
var inline = map[atom.Atom]bool{
	atom.A: true, atom.Abbr: true, atom.B: true, atom.Bdi: true, atom.Bdo: true, atom.Big: true, atom.Cite: true,
	atom.Data: true, atom.Del: true, atom.Dfn: true, atom.Em: true, atom.Font: true, atom.I: true, atom.Ins: true,
	atom.Label: true, atom.Mark: true, atom.Q: true, atom.S: true, atom.Small: true, atom.Span: true,
	atom.Strike: true, atom.Strong: true, atom.Sub: true, atom.Sup: true, atom.Time: true, atom.Tt: true,
	atom.U: true,
}

// opaque elements are kept whole and untranslated: <n/> in a run. Code
// stays code, and an image, a video or an embed stays what it was.
var opaque = map[atom.Atom]bool{
	atom.Br: true, atom.Img: true, atom.Wbr: true, atom.Code: true, atom.Kbd: true, atom.Samp: true, atom.Var: true,
	atom.Iframe: true, atom.Video: true, atom.Audio: true, atom.Svg: true, atom.Math: true, atom.Input: true,
	atom.Textarea: true, atom.Select: true, atom.Button: true, atom.Object: true, atom.Embed: true, atom.Canvas: true,
	atom.Picture: true, atom.Source: true, atom.Script: true, atom.Style: true, atom.Template: true,
}

// skipped blocks are not looked inside: preformatted text is code.
var skipped = map[atom.Atom]bool{atom.Pre: true, atom.Script: true, atom.Style: true, atom.Template: true}

func parseHTML(fragment string) (*htmlDoc, error) {
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), root)
	if err != nil {
		return nil, fmt.Errorf("translate: parse HTML: %w", err)
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	doc := &htmlDoc{root: root}
	doc.walk(root)
	return doc, nil
}

// walk collects the runs of inline content in n's children, and walks into
// each block child.
func (d *htmlDoc) walk(n *html.Node) {
	var pending []*html.Node
	flush := func() {
		if len(pending) > 0 {
			d.addRun(n, pending)
			pending = nil
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode || c.Type == html.CommentNode:
			pending = append(pending, c)
		case c.Type == html.ElementNode && opaque[c.DataAtom]:
			pending = append(pending, c)
		case c.Type == html.ElementNode && inline[c.DataAtom] && !holdsBlock(c):
			pending = append(pending, c)
		case c.Type == html.ElementNode:
			flush()
			if !skipped[c.DataAtom] {
				d.walk(c)
			}
		default:
			flush()
		}
	}
	flush()
}

// holdsBlock reports whether an inline element wraps a block (a link around
// a paragraph), which is then walked as a block itself.
func holdsBlock(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || opaque[c.DataAtom] {
			continue
		}
		if !inline[c.DataAtom] || holdsBlock(c) {
			return true
		}
	}
	return false
}

// addRun writes nodes as a placeholder string, and keeps it when it has
// words to translate.
func (d *htmlDoc) addRun(parent *html.Node, nodes []*html.Node) {
	r := &run{parent: parent, nodes: nodes, tags: map[int]tag{}, elements: map[int]*html.Node{}}
	var text, plain strings.Builder
	next := 0
	var write func(n *html.Node, in int)
	write = func(n *html.Node, in int) {
		switch {
		case n.Type == html.TextNode:
			text.WriteString(n.Data)
			plain.WriteString(n.Data)
		case n.Type == html.ElementNode && inline[n.DataAtom]:
			next++
			id := next
			r.tags[id], r.elements[id] = tag{parent: in}, n
			text.WriteString("<" + strconv.Itoa(id) + ">")
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				write(c, id)
			}
			text.WriteString("</" + strconv.Itoa(id) + ">")
		default: // opaque, or a comment
			next++
			r.tags[next], r.elements[next] = tag{parent: in, void: true}, n
			text.WriteString("<" + strconv.Itoa(next) + "/>")
		}
	}
	for _, n := range nodes {
		write(n, 0)
	}
	if !hasLetters(plain.String()) || placeholderPattern.MatchString(plain.String()) {
		// Nothing to translate; or words that look like placeholders,
		// which the answer could not be told apart from: left as written.
		return
	}
	full := text.String()
	trimmed := strings.TrimSpace(full)
	r.lead = full[:strings.Index(full, trimmed)]
	r.trail = full[len(r.lead)+len(trimmed):]
	r.text, r.plain = trimmed, strings.TrimSpace(plain.String())
	d.runs = append(d.runs, r)
}

var placeholderPattern = regexp.MustCompile(`</?\d+/?>`)

// rebuild puts each run's translation in place of its nodes and renders
// the fragment.
func (d *htmlDoc) rebuild(translated []string) (string, error) {
	if len(translated) != len(d.runs) {
		return "", fmt.Errorf("%w: %d runs, %d translations", ErrMismatch, len(d.runs), len(translated))
	}
	for i, r := range d.runs {
		nodes, err := parsePlaceholders(translated[i], r.tags)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrMismatch, err)
		}
		r.replace(nodes)
	}
	var out bytes.Buffer
	for c := d.root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&out, c); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

// replace swaps the run's original nodes for built, the tree the
// translation describes.
func (r *run) replace(built []builtNode) {
	anchor := r.nodes[0]
	insert := func(n *html.Node) { r.parent.InsertBefore(n, anchor) }
	if r.lead != "" {
		insert(&html.Node{Type: html.TextNode, Data: r.lead})
	}
	for _, b := range built {
		insert(b.materialise(r.elements))
	}
	if r.trail != "" {
		insert(&html.Node{Type: html.TextNode, Data: r.trail})
	}
	for _, n := range r.nodes {
		r.parent.RemoveChild(n)
	}
}

// builtNode is a node of a translated run: text, or the element behind a
// placeholder with what the translation put inside it.
type builtNode struct {
	text     string
	id       int
	children []builtNode
}

func (b builtNode) materialise(elements map[int]*html.Node) *html.Node {
	if b.id == 0 {
		return &html.Node{Type: html.TextNode, Data: b.text}
	}
	original := elements[b.id]
	if b.children == nil && !inline[original.DataAtom] {
		return clone(original) // opaque: as it was, deep
	}
	n := &html.Node{Type: original.Type, Data: original.Data, DataAtom: original.DataAtom, Namespace: original.Namespace,
		Attr: append([]html.Attribute(nil), original.Attr...)}
	for _, c := range b.children {
		n.AppendChild(c.materialise(elements))
	}
	return n
}

func clone(n *html.Node) *html.Node {
	c := &html.Node{Type: n.Type, Data: n.Data, DataAtom: n.DataAtom, Namespace: n.Namespace, Attr: append([]html.Attribute(nil), n.Attr...)}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		c.AppendChild(clone(child))
	}
	return c
}

var tokenSplit = regexp.MustCompile(`<(/?)(\d+)(/?)>`)

// parsePlaceholders reads a translated run and checks that it holds every
// placeholder of tags once, each inside the one it was inside, a wrapping
// one opened and closed and a standalone one standing alone.
func parsePlaceholders(s string, tags map[int]tag) ([]builtNode, error) {
	type frame struct {
		id       int
		children []builtNode
	}
	stack := []frame{{}}
	seen := map[int]bool{}
	appendText := func(text string) {
		if text != "" {
			top := &stack[len(stack)-1]
			top.children = append(top.children, builtNode{text: text})
		}
	}
	pos := 0
	for _, m := range tokenSplit.FindAllStringSubmatchIndex(s, -1) {
		appendText(s[pos:m[0]])
		pos = m[1]
		closing, selfClosing := m[3] > m[2], m[7] > m[6]
		id, _ := strconv.Atoi(s[m[4]:m[5]])
		want, known := tags[id]
		if !known {
			return nil, fmt.Errorf("placeholder %d is not in the source", id)
		}
		if closing {
			if selfClosing || len(stack) == 1 || stack[len(stack)-1].id != id {
				return nil, fmt.Errorf("placeholder %d is closed out of place", id)
			}
			done := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			top := &stack[len(stack)-1]
			children := done.children
			if children == nil {
				children = []builtNode{}
			}
			top.children = append(top.children, builtNode{id: id, children: children})
			continue
		}
		if seen[id] {
			return nil, fmt.Errorf("placeholder %d appears twice", id)
		}
		seen[id] = true
		if want.parent != stack[len(stack)-1].id {
			return nil, fmt.Errorf("placeholder %d moved out of the element it was in", id)
		}
		if selfClosing != want.void {
			return nil, fmt.Errorf("placeholder %d changed its form", id)
		}
		if selfClosing {
			top := &stack[len(stack)-1]
			top.children = append(top.children, builtNode{id: id})
			continue
		}
		stack = append(stack, frame{id: id})
	}
	appendText(s[pos:])
	if len(stack) != 1 {
		return nil, fmt.Errorf("placeholder %d is never closed", stack[len(stack)-1].id)
	}
	for id := range tags {
		if !seen[id] {
			return nil, fmt.Errorf("placeholder %d is missing", id)
		}
	}
	if len(stack[0].children) == 0 {
		return nil, errors.New("it came back empty")
	}
	return stack[0].children, nil
}
