package safetext

import (
	"html"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// markdown is goldmark's CommonMark parser with nothing added: no tables,
// no autolinking of bare www. addresses, no footnotes. Built once — a
// parser holds no per-document state.
var markdown = parser.NewParser(
	parser.WithBlockParsers(parser.DefaultBlockParsers()...),
	parser.WithInlineParsers(parser.DefaultInlineParsers()...),
	parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
)

// Parse reads markdown into a tree. It never fails: what it does not keep it
// turns into text — raw HTML is shown as the characters it was written
// with, an image as its alt text, a link policy refuses as its text alone.
// Source past MaxSource bytes is cut, and nesting past MaxDepth is kept as
// text.
func Parse(source string, policy LinkPolicy) []Node {
	source = Clean(source)
	if len(source) > MaxSource {
		source = strings.ToValidUTF8(source[:MaxSource], "")
	}
	src := []byte(source)
	doc := markdown.Parse(text.NewReader(src))
	w := walker{src: src, policy: policy}
	return clip(w.blocks(doc, 1), 1)
}

// clip keeps a tree within MaxDepth: a node at the deepest level keeps no
// children — it becomes the text it held — and a list one level above it is
// text too, since a list holds items only and its items would sit there.
func clip(nodes []Node, level int) []Node {
	for i := range nodes {
		n := &nodes[i]
		if len(n.Children) == 0 {
			continue
		}
		if level >= MaxDepth || level+1 == MaxDepth && n.Kind == List {
			*n = Node{Kind: Text, Text: PlainText([]Node{*n})}
			continue
		}
		n.Children = clip(n.Children, level+1)
	}
	return nodes
}

type walker struct {
	src    []byte
	policy LinkPolicy
	count  int
}

// blocks converts the block children of parent.
func (w *walker) blocks(parent ast.Node, depth int) []Node {
	var out []Node
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if w.count >= MaxNodes {
			break
		}
		if depth > MaxDepth {
			if s := strings.TrimSpace(w.plain(child)); s != "" {
				out = append(out, w.node(Node{Kind: Paragraph, Children: []Node{{Kind: Text, Text: s}}}))
			}
			continue
		}
		switch n := child.(type) {
		case *ast.Paragraph:
			if inline := w.inlines(n, depth+1); len(inline) > 0 {
				out = append(out, w.node(Node{Kind: Paragraph, Children: inline}))
			}
		case *ast.TextBlock:
			// A tight list item's text: its inlines sit in the item
			// directly, as a browser shows a tight list.
			out = append(out, w.inlines(n, depth)...)
		case *ast.Heading:
			level := max(n.Level, MinHeading)
			out = append(out, w.node(Node{Kind: Heading, Level: min(level, MaxHeading), Children: w.inlines(n, depth+1)}))
		case *ast.FencedCodeBlock:
			lang := ""
			if n.Info != nil {
				lang = cleanLang(string(n.Language(w.src)))
			}
			out = append(out, w.node(Node{Kind: CodeBlock, Lang: lang, Text: w.lines(n)}))
		case *ast.CodeBlock:
			out = append(out, w.node(Node{Kind: CodeBlock, Text: w.lines(n)}))
		case *ast.Blockquote:
			out = append(out, w.node(Node{Kind: Blockquote, Children: w.blocks(n, depth+1)}))
		case *ast.List:
			list := Node{Kind: List, Ordered: n.IsOrdered()}
			if list.Ordered && n.Start != 1 {
				list.Start = max(n.Start, 0)
			}
			w.count++
			for item := n.FirstChild(); item != nil; item = item.NextSibling() {
				if w.count >= MaxNodes {
					break
				}
				list.Children = append(list.Children, w.node(Node{Kind: Item, Children: w.blocks(item, depth+2)}))
			}
			out = append(out, list)
		case *ast.HTMLBlock:
			// Raw HTML is never markup here: it is shown as written.
			raw := w.lines(n)
			if n.HasClosure() {
				raw += string(n.ClosureLine.Value(w.src))
			}
			if raw = strings.TrimRight(raw, "\n"); raw != "" {
				out = append(out, w.node(Node{Kind: Paragraph, Children: []Node{w.node(Node{Kind: Text, Text: raw})}}))
			}
		case *ast.ThematicBreak:
			// Dropped: a rule carries nothing to read.
		default:
			out = append(out, w.blocks(child, depth+1)...)
		}
	}
	return out
}

// inlines converts the inline children of parent, merging neighbouring text.
func (w *walker) inlines(parent ast.Node, depth int) []Node {
	var out []Node
	add := func(nodes ...Node) {
		for _, node := range nodes {
			if node.Kind == Text {
				if node.Text == "" {
					continue
				}
				if last := len(out) - 1; last >= 0 && out[last].Kind == Text {
					out[last].Text += node.Text
					continue
				}
			}
			out = append(out, node)
		}
	}
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if w.count >= MaxNodes {
			break
		}
		if depth > MaxDepth {
			add(Node{Kind: Text, Text: w.plain(child)})
			continue
		}
		switch n := child.(type) {
		case *ast.Text:
			add(Node{Kind: Text, Text: unescape(n.Segment.Value(w.src))})
			switch {
			case n.HardLineBreak():
				add(w.node(Node{Kind: Break}))
			case n.SoftLineBreak():
				add(Node{Kind: Text, Text: "\n"})
			}
		case *ast.String:
			value := string(n.Value)
			if !n.IsCode() && !n.IsRaw() {
				value = unescape(n.Value)
			}
			add(Node{Kind: Text, Text: value})
		case *ast.CodeSpan:
			add(w.node(Node{Kind: Code, Text: w.code(n)}))
		case *ast.Emphasis:
			kind := Em
			if n.Level >= 2 {
				kind = Strong
			}
			add(w.node(Node{Kind: kind, Children: w.inlines(n, depth+1)}))
		case *ast.Link:
			label := w.inlines(n, depth+1)
			if href, ok := w.policy.CheckLink(unescape(n.Destination)); ok && len(label) > 0 {
				add(w.node(Node{Kind: Link, Href: href, Children: label}))
			} else {
				add(label...)
			}
		case *ast.AutoLink:
			label := string(n.Label(w.src))
			destination := string(n.URL(w.src))
			if n.AutoLinkType == ast.AutoLinkEmail {
				destination = "mailto:" + destination
			}
			if href, ok := w.policy.CheckLink(destination); ok {
				add(w.node(Node{Kind: Link, Href: href, Children: []Node{{Kind: Text, Text: label}}}))
			} else {
				add(Node{Kind: Text, Text: label})
			}
		case *ast.Image:
			// No images: what the alt text says, as text.
			add(Node{Kind: Text, Text: w.plain(n)})
		case *ast.RawHTML:
			add(Node{Kind: Text, Text: string(n.Segments.Value(w.src))})
		default:
			add(w.inlines(child, depth+1)...)
		}
	}
	for i := range out {
		if out[i].Kind == Text {
			w.count++
		}
	}
	return out
}

// node counts a node toward MaxNodes and returns it.
func (w *walker) node(n Node) Node {
	w.count++
	return n
}

func (w *walker) lines(n ast.Node) string {
	var b strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		segment := lines.At(i)
		b.Write(segment.Value(w.src))
	}
	return b.String()
}

// code is a code span's text: raw, a line ending read as a space, as
// CommonMark has it.
func (w *walker) code(n ast.Node) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			value := t.Segment.Value(w.src)
			b.WriteString(strings.ReplaceAll(string(value), "\n", " "))
		} else if s, ok := c.(*ast.String); ok {
			b.WriteString(string(s.Value))
		}
	}
	return b.String()
}

// plain is a node's text with every mark dropped, for an image's alt text
// and for content nested past MaxDepth.
func (w *walker) plain(n ast.Node) string {
	var b strings.Builder
	_ = ast.Walk(n, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := node.(type) {
		case *ast.Text:
			b.WriteString(unescape(t.Segment.Value(w.src)))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.WriteString(string(t.Value))
		case *ast.AutoLink:
			b.WriteString(string(t.Label(w.src)))
		case *ast.RawHTML:
			b.WriteString(string(t.Segments.Value(w.src)))
		default:
			if node.Type() == ast.TypeBlock && node.Lines() != nil && node.Lines().Len() > 0 && !node.HasChildren() {
				b.WriteString(w.lines(node))
			}
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// unescape is CommonMark's reading of text: a backslash before ASCII
// punctuation is the punctuation itself, and an entity or numeric character
// reference is the character it names, in one pass from the left — so
// "\&amp;" is the five characters "&amp;", not "&". U+0000 becomes U+FFFD.
func unescape(value []byte) string {
	if !strings.ContainsAny(string(value), "\\&\x00") {
		return string(value)
	}
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c == '\\' && i+1 < len(value) && isASCIIPunct(value[i+1]):
			b.WriteByte(value[i+1])
			i++
		case c == '&':
			end := -1
			for j := i + 1; j < len(value) && j <= i+33; j++ {
				if value[j] == ';' {
					end = j
					break
				}
			}
			if end > i+1 {
				reference := string(value[i : end+1])
				if resolved := html.UnescapeString(reference); resolved != reference {
					b.WriteString(Clean(strings.ReplaceAll(resolved, "\x00", "\uFFFD")))
					i = end
					continue
				}
			}
			b.WriteByte('&')
		case c == 0:
			b.WriteString("\uFFFD")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isASCIIPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}
