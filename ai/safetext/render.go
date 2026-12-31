package safetext

import (
	"html"
	"strconv"
	"strings"
)

// HTML renders a tree as HTML for a page rendered on the server. Every text
// node is escaped; the only tags are the ones the kinds map to; a link gets
// rel="noopener noreferrer nofollow" and target="_blank", and its href is
// checked again here, so a tree built by hand or read back from storage
// cannot carry a javascript: link through. A node of a kind this package
// does not know renders its text alone.
func HTML(nodes []Node) string {
	var b strings.Builder
	renderHTML(&b, nodes)
	return b.String()
}

// MarkdownToHTML is Parse followed by HTML.
func MarkdownToHTML(source string, policy LinkPolicy) string {
	return HTML(Parse(source, policy))
}

var htmlTags = map[Kind]string{
	Paragraph: "p", Strong: "strong", Em: "em", Code: "code", Item: "li", Blockquote: "blockquote",
}

func renderHTML(b *strings.Builder, nodes []Node) {
	for _, node := range nodes {
		switch node.Kind {
		case Text:
			b.WriteString(html.EscapeString(Clean(node.Text)))
		case Break:
			b.WriteString("<br>")
		case Code:
			b.WriteString("<code>")
			b.WriteString(html.EscapeString(Clean(node.Text)))
			b.WriteString("</code>")
		case CodeBlock:
			b.WriteString("<pre><code")
			if lang := cleanLang(node.Lang); lang != "" {
				b.WriteString(` class="language-`)
				b.WriteString(html.EscapeString(lang))
				b.WriteByte('"')
			}
			b.WriteByte('>')
			b.WriteString(html.EscapeString(Clean(node.Text)))
			b.WriteString("</code></pre>")
		case Heading:
			level := strconv.Itoa(min(max(node.Level, MinHeading), MaxHeading))
			b.WriteString("<h" + level + ">")
			renderHTML(b, node.Children)
			b.WriteString("</h" + level + ">")
		case List:
			tag := "ul"
			if node.Ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag)
			if node.Ordered && node.Start > 0 && node.Start != 1 {
				b.WriteString(` start="` + strconv.Itoa(node.Start) + `"`)
			}
			b.WriteByte('>')
			renderHTML(b, node.Children)
			b.WriteString("</" + tag + ">")
		case Link:
			href, _, ok := checkURL(node.Href)
			if !ok {
				renderHTML(b, node.Children)
				continue
			}
			b.WriteString(`<a href="`)
			b.WriteString(html.EscapeString(href))
			b.WriteString(`" rel="noopener noreferrer nofollow" target="_blank">`)
			renderHTML(b, node.Children)
			b.WriteString("</a>")
		default:
			tag, ok := htmlTags[node.Kind]
			if !ok {
				b.WriteString(html.EscapeString(Clean(node.Text)))
				renderHTML(b, node.Children)
				continue
			}
			b.WriteString("<" + tag + ">")
			renderHTML(b, node.Children)
			b.WriteString("</" + tag + ">")
		}
	}
}

// PlainText renders a tree as text, for an email, a search index or a
// transcript: blocks separated by a blank line, list items marked "- " or
// "1. ", quotes prefixed "> ", and a link written as its text followed by
// its address in parentheses unless the text already is the address.
func PlainText(nodes []Node) string {
	var blocks []string
	for _, node := range nodes {
		if s := strings.TrimRight(plainBlock(node), "\n "); strings.TrimSpace(s) != "" {
			blocks = append(blocks, s)
		}
	}
	return strings.Join(blocks, "\n\n")
}

// MarkdownToText is Parse followed by PlainText.
func MarkdownToText(source string, policy LinkPolicy) string {
	return PlainText(Parse(source, policy))
}

func plainBlock(node Node) string {
	switch node.Kind {
	case Paragraph, Heading:
		return plainInline(node.Children)
	case CodeBlock:
		return Clean(node.Text)
	case Blockquote:
		inner := PlainText(node.Children)
		lines := strings.Split(inner, "\n")
		for i, line := range lines {
			lines[i] = strings.TrimRight("> "+line, " ")
		}
		return strings.Join(lines, "\n")
	case List:
		var items []string
		number := max(node.Start, 1)
		for _, item := range node.Children {
			marker := "- "
			if node.Ordered {
				marker = strconv.Itoa(number) + ". "
				number++
			}
			body := plainItem(item.Children)
			indent := strings.Repeat(" ", len(marker))
			lines := strings.Split(body, "\n")
			for i := range lines {
				if i == 0 {
					lines[i] = marker + lines[i]
				} else if lines[i] != "" {
					lines[i] = indent + lines[i]
				}
			}
			items = append(items, strings.Join(lines, "\n"))
		}
		return strings.Join(items, "\n")
	case Item:
		return plainItem(node.Children)
	}
	return plainInline([]Node{node})
}

// plainItem is a list item's content: its inline run, then any blocks it
// holds — a nested list, a second paragraph — each on its own line.
func plainItem(children []Node) string {
	var parts []string
	var inline []Node
	flush := func() {
		if len(inline) > 0 {
			parts = append(parts, plainInline(inline))
			inline = nil
		}
	}
	for _, child := range children {
		if isBlock(child.Kind) {
			flush()
			parts = append(parts, plainBlock(child))
			continue
		}
		inline = append(inline, child)
	}
	flush()
	return strings.Join(parts, "\n")
}

func isBlock(kind Kind) bool {
	switch kind {
	case Paragraph, Heading, CodeBlock, Blockquote, List, Item:
		return true
	}
	return false
}

func plainInline(nodes []Node) string {
	var b strings.Builder
	for _, node := range nodes {
		switch node.Kind {
		case Text, Code:
			b.WriteString(Clean(node.Text))
		case Break:
			b.WriteByte('\n')
		case Link:
			label := plainInline(node.Children)
			b.WriteString(label)
			href, _, ok := checkURL(node.Href)
			if ok && href != label && strings.TrimPrefix(href, "mailto:") != label {
				b.WriteString(" (" + href + ")")
			}
		default:
			if isBlock(node.Kind) {
				b.WriteString(plainBlock(node))
				continue
			}
			b.WriteString(Clean(node.Text))
			b.WriteString(plainInline(node.Children))
		}
	}
	return b.String()
}
