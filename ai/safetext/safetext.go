// Package safetext turns markdown a language model wrote into a tree of
// plain nodes that a page can render without ever parsing HTML.
//
// A model's answer is untrusted text: anything it read — a customer's post, a
// help article, a web page — can steer what it writes, including markup. So
// nothing it writes is passed through as HTML. Parse reads a small subset of
// markdown (paragraphs, bold, italic, inline code, code blocks, lists, links,
// line breaks, headings from h3 down, block quotes) into Nodes; everything
// else, raw HTML included, becomes text. A client renders the tree with
// elements and text nodes — never innerHTML — so no sanitiser on the client
// has to be right. The tree marshals to JSON for that.
//
// Links survive only when they pass a LinkPolicy: http, https or mailto, no
// credentials in the URL, and, when the policy names them, an allowed host.
// Any other link keeps its text and loses its link, which defeats "click here
// to verify your account" planted in something the model read. Images are
// never rendered: their alt text is.
//
// Two renderers cover the server's own surfaces: PlainText for email,
// search and transcripts, and HTML for a page rendered on the server, which
// escapes every text node and gives each link
// rel="noopener noreferrer nofollow" and target="_blank".
//
// Parsing is CommonMark, by github.com/yuin/goldmark's parser alone; its
// HTML renderer is never used.
package safetext

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Kind is the closed set of node kinds. A client that meets a kind it does
// not know renders its text, never its markup.
type Kind string

const (
	Paragraph  Kind = "paragraph"
	Text       Kind = "text"
	Strong     Kind = "strong"
	Em         Kind = "em"
	Code       Kind = "code"
	CodeBlock  Kind = "code_block"
	List       Kind = "list"
	Item       Kind = "item"
	Blockquote Kind = "blockquote"
	Heading    Kind = "heading"
	Link       Kind = "link"
	Break      Kind = "br"
)

// Limits on what Parse reads and what Validate accepts.
const (
	// MaxSource is the most markdown Parse reads, in bytes; the rest is cut.
	MaxSource = 64 << 10
	// MaxDepth is how deeply nodes nest. Deeper content is kept as text.
	MaxDepth = 16
	// MaxNodes is the most nodes one tree holds.
	MaxNodes = 10000
	// MaxURL is the longest link Parse keeps, in bytes.
	MaxURL = 2048
	// MinHeading is the largest heading kept: h1 and h2 become h3, so an
	// answer never competes with the page it is shown on.
	MinHeading = 3
	// MaxHeading is the smallest heading.
	MaxHeading = 6
)

// Node is one element of a tree. Which fields a node carries depends on its
// kind: Text on text, code and code_block; Lang on code_block; Level on
// heading; Ordered and Start on list; Href on link; Children on paragraph,
// strong, em, list, item, blockquote, heading and link.
type Node struct {
	Kind     Kind   `json:"type"`
	Text     string `json:"text,omitempty"`
	Lang     string `json:"lang,omitempty"`
	Level    int    `json:"level,omitempty"`
	Ordered  bool   `json:"ordered,omitempty"`
	Start    int    `json:"start,omitempty"`
	Href     string `json:"href,omitempty"`
	Children []Node `json:"children,omitempty"`
}

// LinkPolicy decides which links stay links. The zero value keeps any http,
// https or mailto link without credentials in it.
type LinkPolicy struct {
	// AllowHost, when set, must report true for a link's host — for mailto,
	// the address's domain — or the link is dropped and its text kept. Hosts
	// builds one from a list.
	AllowHost func(host string) bool
}

// Hosts allows exactly the hosts named, case-insensitively, and the
// subdomains of any written "*.example.com". A port is ignored.
func Hosts(hosts ...string) func(host string) bool {
	exact := make(map[string]struct{}, len(hosts))
	var suffixes []string
	for _, host := range hosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if rest, ok := strings.CutPrefix(host, "*."); ok && rest != "" {
			suffixes = append(suffixes, "."+rest)
			continue
		}
		if host != "" {
			exact[host] = struct{}{}
		}
	}
	return func(host string) bool {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if _, ok := exact[host]; ok {
			return true
		}
		for _, suffix := range suffixes {
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
		return false
	}
}

// CheckLink returns the link as it will be written when policy keeps it, or
// false. Only absolute http, https and mailto URLs pass; one carrying a user
// name or password ("https://bank.example@evil.example") never does.
func (p LinkPolicy) CheckLink(raw string) (string, bool) {
	href, host, ok := checkURL(raw)
	if !ok {
		return "", false
	}
	if p.AllowHost != nil && !p.AllowHost(host) {
		return "", false
	}
	return href, true
}

// checkURL is CheckLink without the host policy: the scheme, the shape and
// the length. It returns the URL as written back and the host the policy
// judges.
func checkURL(raw string) (href, host string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxURL {
		return "", "", false
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f || dropped(r, false) || r == '\\' {
			return "", "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" && u.Scheme != "mailto" {
		return "", "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" || u.Hostname() == "" {
			return "", "", false
		}
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		host = u.Hostname()
	case "mailto":
		u.Scheme = "mailto"
		address := u.Opaque
		if address == "" {
			address = u.Path
		}
		at := strings.LastIndexByte(address, '@')
		if at <= 0 || at == len(address)-1 || u.Host != "" {
			return "", "", false
		}
		host = strings.ToLower(address[at+1:])
	default:
		return "", "", false
	}
	href = u.String()
	if len(href) > MaxURL {
		return "", "", false
	}
	return href, host, true
}

// ErrInvalid is what Validate wraps for a tree no Parse could have produced.
var ErrInvalid = errors.New("safetext: invalid node tree")

// Validate checks a tree received from somewhere else — a stored message, a
// client — against what Parse produces: known kinds only, each carrying
// only its own fields, headings from 3 to 6, links that pass policy, text
// with nothing Clean would remove, and no deeper or larger than the limits.
func Validate(nodes []Node, policy LinkPolicy) error {
	count := 0
	return validate(nodes, policy, 1, &count)
}

func validate(nodes []Node, policy LinkPolicy, depth int, count *int) error {
	if len(nodes) > 0 && depth > MaxDepth {
		return fmt.Errorf("%w: nested deeper than %d", ErrInvalid, MaxDepth)
	}
	for _, node := range nodes {
		*count++
		if *count > MaxNodes {
			return fmt.Errorf("%w: more than %d nodes", ErrInvalid, MaxNodes)
		}
		if !IsClean(node.Text) {
			return fmt.Errorf("%w: %s text holds control or bidirectional characters", ErrInvalid, node.Kind)
		}
		leaf := node.Kind == Text || node.Kind == Code || node.Kind == CodeBlock || node.Kind == Break
		switch {
		case !knownKind(node.Kind):
			return fmt.Errorf("%w: unknown node type %q", ErrInvalid, node.Kind)
		case leaf && len(node.Children) > 0:
			return fmt.Errorf("%w: %s cannot have children", ErrInvalid, node.Kind)
		case node.Text != "" && node.Kind != Text && node.Kind != Code && node.Kind != CodeBlock:
			return fmt.Errorf("%w: %s cannot carry text", ErrInvalid, node.Kind)
		case node.Lang != "" && (node.Kind != CodeBlock || cleanLang(node.Lang) != node.Lang):
			return fmt.Errorf("%w: a language belongs on a code block, in letters, digits and +-.#_", ErrInvalid)
		case node.Kind == Heading && (node.Level < MinHeading || node.Level > MaxHeading):
			return fmt.Errorf("%w: heading level %d is outside %d–%d", ErrInvalid, node.Level, MinHeading, MaxHeading)
		case node.Kind != Heading && node.Level != 0:
			return fmt.Errorf("%w: only a heading has a level", ErrInvalid)
		case node.Kind != List && (node.Ordered || node.Start != 0):
			return fmt.Errorf("%w: only a list is ordered", ErrInvalid)
		case node.Start < 0:
			return fmt.Errorf("%w: a list cannot start below zero", ErrInvalid)
		case node.Kind == Link:
			href, ok := policy.CheckLink(node.Href)
			if !ok || href != node.Href {
				return fmt.Errorf("%w: link %q is not allowed", ErrInvalid, node.Href)
			}
		case node.Href != "":
			return fmt.Errorf("%w: only a link has an href", ErrInvalid)
		}
		if node.Kind == List {
			for _, child := range node.Children {
				if child.Kind != Item {
					return fmt.Errorf("%w: a list holds items only", ErrInvalid)
				}
			}
		}
		if err := validate(node.Children, policy, depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

func knownKind(kind Kind) bool {
	switch kind {
	case Paragraph, Text, Strong, Em, Code, CodeBlock, List, Item, Blockquote, Heading, Link, Break:
		return true
	}
	return false
}

// cleanLang keeps a code block's language to a short word: letters, digits
// and + - . # _, at most 32 of them. Anything else is dropped.
func cleanLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if len(lang) > 32 {
		return ""
	}
	for _, r := range lang {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+-.#_", r)) {
			return ""
		}
	}
	return lang
}
