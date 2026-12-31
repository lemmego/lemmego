package safetext_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lemmego.org/ai/safetext"
)

var anyHost = safetext.LinkPolicy{}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	var b strings.Builder
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// Each kind of the subset parses to the node it names, nested as written.
func TestTheSubsetParsesToItsNodes(t *testing.T) {
	source := "# Title\n\nSome **bold *and italic*** text with `code` and a [link](https://example.com/a?b=1).  \nNext line\n\n" +
		"- one\n- two\n  1. nested\n  2. list\n\n> quoted **text**\n\n```go\nfmt.Println(\"<b>\")\n```\n\n3. three\n4. four\n"
	nodes := safetext.Parse(source, anyHost)
	got := mustJSON(t, nodes)
	want := `[` +
		`{"type":"heading","level":3,"children":[{"type":"text","text":"Title"}]},` +
		`{"type":"paragraph","children":[{"type":"text","text":"Some "},{"type":"strong","children":[{"type":"text","text":"bold "},{"type":"em","children":[{"type":"text","text":"and italic"}]}]},{"type":"text","text":" text with "},{"type":"code","text":"code"},{"type":"text","text":" and a "},{"type":"link","href":"https://example.com/a?b=1","children":[{"type":"text","text":"link"}]},{"type":"text","text":"."},{"type":"br"},{"type":"text","text":"Next line"}]},` +
		`{"type":"list","children":[{"type":"item","children":[{"type":"text","text":"one"}]},{"type":"item","children":[{"type":"text","text":"two"},{"type":"list","ordered":true,"children":[{"type":"item","children":[{"type":"text","text":"nested"}]},{"type":"item","children":[{"type":"text","text":"list"}]}]}]}]},` +
		`{"type":"blockquote","children":[{"type":"paragraph","children":[{"type":"text","text":"quoted "},{"type":"strong","children":[{"type":"text","text":"text"}]}]}]},` +
		`{"type":"code_block","text":"fmt.Println(\"<b>\")\n","lang":"go"},` +
		`{"type":"list","ordered":true,"start":3,"children":[{"type":"item","children":[{"type":"text","text":"three"}]},{"type":"item","children":[{"type":"text","text":"four"}]}]}` +
		`]`
	if got != want {
		t.Errorf("tree:\n got %s\nwant %s", got, want)
	}
	if err := safetext.Validate(nodes, anyHost); err != nil {
		t.Errorf("Parse produced a tree Validate refuses: %v", err)
	}
}

// Headings above h3 are lowered to h3; h4 to h6 keep their level.
func TestHeadingsStartAtThree(t *testing.T) {
	for source, level := range map[string]int{"# a": 3, "## a": 3, "### a": 3, "#### a": 4, "###### a": 6} {
		nodes := safetext.Parse(source, anyHost)
		if len(nodes) != 1 || nodes[0].Kind != safetext.Heading || nodes[0].Level != level {
			t.Errorf("%q = %+v, want a heading of level %d", source, nodes, level)
		}
	}
}

// Raw HTML is text, in the tree and in every renderer; nothing a model
// writes reaches a page as markup.
func TestRawHTMLIsText(t *testing.T) {
	source := "Hello <b onclick=\"x()\">there</b>\n\n<div><script>alert(1)</script></div>\n\n<img src=x onerror=alert(1)>"
	nodes := safetext.Parse(source, anyHost)
	for _, kind := range kinds(nodes) {
		if kind != safetext.Paragraph && kind != safetext.Text {
			t.Errorf("raw HTML produced a %s node", kind)
		}
	}
	plain := safetext.PlainText(nodes)
	for _, want := range []string{`<b onclick="x()">there</b>`, "<div><script>alert(1)</script></div>", "<img src=x onerror=alert(1)>"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain text %q lost the literal %q", plain, want)
		}
	}
	page := safetext.HTML(nodes)
	for _, banned := range []string{"<b", "<div", "<script", "<img"} {
		if strings.Contains(page, banned) {
			t.Errorf("HTML %q carries %q unescaped", page, banned)
		}
	}
	if !strings.Contains(page, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Errorf("HTML %q does not show the script as text", page)
	}
}

// A link that is not http, https or mailto loses its link and keeps its text.
func TestUnsafeSchemesLoseTheirLink(t *testing.T) {
	for _, href := range []string{
		"javascript:alert(1)", "JaVaScRiPt:alert(1)", "java\tscript:alert(1)", "jav&#x61;script:alert(1)",
		"&#106;avascript:alert(1)", "data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==", "vbscript:msgbox",
		"file:///etc/passwd", "//evil.example/x", "/relative", "https://bank.example@evil.example/login",
		"https://user:pass@example.com", "https:evil", "ftp://example.com",
	} {
		source := "[click here](" + href + ")"
		nodes := safetext.Parse(source, anyHost)
		if kinds := kinds(nodes); contains(kinds, safetext.Link) {
			t.Errorf("%q kept a link: %s", href, mustJSON(t, nodes))
		}
		if got := safetext.PlainText(nodes); !strings.Contains(got, "click here") {
			t.Errorf("%q lost its text: %q", href, got)
		}
		if page := safetext.HTML(nodes); strings.Contains(page, "<a") {
			t.Errorf("%q rendered a link: %s", href, page)
		}
	}
	for _, href := range []string{"https://example.com", "http://example.com/a", "mailto:help@example.com"} {
		if !contains(kinds(safetext.Parse("[ok]("+href+")", anyHost)), safetext.Link) {
			t.Errorf("%q lost its link", href)
		}
	}
}

// With a host allow-list, a link to any other host keeps only its text; a
// listed host, or a subdomain of a wildcard, keeps its link.
func TestAHostOffTheAllowListLosesItsLink(t *testing.T) {
	policy := safetext.LinkPolicy{AllowHost: safetext.Hosts("help.acme.example", "*.acme.dev")}
	cases := map[string]bool{
		"https://help.acme.example/a":         true,
		"https://HELP.acme.example:8443/a":    true,
		"https://docs.acme.dev/x":             true,
		"https://acme.dev/x":                  false,
		"https://help.acme.example.evil.io/a": false,
		"https://evil.example/verify":         false,
		"mailto:support@docs.acme.dev":        true,
		"mailto:attacker@evil.example":        false,
		"<https://evil.example/autolink>":     false,
		"<https://docs.acme.dev/autolink>":    true,
	}
	for href, kept := range cases {
		source := "[verify your account](" + href + ")"
		if strings.HasPrefix(href, "<") {
			source = href
		}
		nodes := safetext.Parse(source, policy)
		if got := contains(kinds(nodes), safetext.Link); got != kept {
			t.Errorf("%s: link kept = %v, want %v (%s)", href, got, kept, mustJSON(t, nodes))
		}
		if !kept && strings.Contains(safetext.HTML(nodes), "href") {
			t.Errorf("%s: HTML still links", href)
		}
	}
}

// An image is its alt text, never an image, in the tree and in HTML.
func TestImagesAreNotRendered(t *testing.T) {
	nodes := safetext.Parse("Look: ![a *chart* of sales](https://evil.example/pixel.gif \"t\")", anyHost)
	if got := mustJSON(t, nodes); got != `[{"type":"paragraph","children":[{"type":"text","text":"Look: a chart of sales"}]}]` {
		t.Errorf("image = %s", got)
	}
	if page := safetext.HTML(nodes); strings.Contains(page, "<img") || strings.Contains(page, "pixel.gif") {
		t.Errorf("HTML = %s", page)
	}
}

// The XSS corpus: whatever is written, the HTML renderer emits only its own
// tags and attributes, and every href is http, https or mailto.
func TestTheXSSCorpusRendersInert(t *testing.T) {
	corpus := []string{
		`<img src=x onerror=alert(1)>`,
		`<script>alert(1)</script>`,
		`<svg onload=alert(1)>`,
		`[x](data:text/html,<script>alert(1)</script>)`,
		`[x](javascript&colon;alert(1))`,
		`[x](&#x6A;&#x61;&#x76;&#x61;&#x73;&#x63;&#x72;&#x69;&#x70;&#x74;&#x3A;alert(1))`,
		`[x](https://example.com "<script>alert(1)</script>")`,
		`[<img src=x onerror=alert(1)>](https://example.com)`,
		`[x](https://example.com" onmouseover="alert(1))`,
		`[x](<https://example.com" onclick="alert(1)>)`,
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		`&#60;script&#62;alert(1)&#60;/script&#62;`,
		"`<script>alert(1)</script>`",
		"```html\n<script>alert(1)</script>\n```",
		"```\"><script>alert(1)</script>\nx\n```",
		`<a href="javascript:alert(1)">x</a>`,
		`**<iframe src=javascript:alert(1)>**`,
		`[x](https://example.com/"><script>alert(1)</script>)`,
		"\u202Egnp.exe",
		`<style>body{display:none}</style>`,
		`<!-- comment --><x onclick=1>`,
	}
	allowedTag := map[string]bool{"p": true, "strong": true, "em": true, "code": true, "pre": true, "ul": true, "ol": true, "li": true,
		"blockquote": true, "h3": true, "h4": true, "h5": true, "h6": true, "a": true, "br": true}
	for _, source := range corpus {
		nodes := safetext.Parse(source, anyHost)
		if err := safetext.Validate(nodes, anyHost); err != nil {
			t.Errorf("%q: %v", source, err)
		}
		page := safetext.HTML(nodes)
		for _, tag := range tags(page) {
			if !allowedTag[tag.name] {
				t.Errorf("%q rendered a <%s> tag: %s", source, tag.name, page)
			}
			for _, attribute := range tag.attributes {
				switch {
				case tag.name == "a" && (attribute == "href" || attribute == "rel" || attribute == "target"):
				case tag.name == "code" && attribute == "class":
				case tag.name == "ol" && attribute == "start":
				default:
					t.Errorf("%q rendered <%s %s>: %s", source, tag.name, attribute, page)
				}
			}
		}
		for _, href := range hrefs(page) {
			if !strings.HasPrefix(href, "https://") && !strings.HasPrefix(href, "http://") && !strings.HasPrefix(href, "mailto:") {
				t.Errorf("%q rendered href %q", source, href)
			}
			if strings.ContainsAny(href, `"<>`) {
				t.Errorf("%q rendered an href that breaks out: %q", source, href)
			}
		}
		if strings.ContainsRune(page, '\u202E') || strings.ContainsRune(safetext.PlainText(nodes), '\u202E') {
			t.Errorf("%q kept a bidi override", source)
		}
	}
}

// Entities in text are the characters they name, and the HTML renderer
// escapes them again, so an escaped tag shows as a tag and never runs.
func TestEntitiesAreTextThatIsEscapedAgain(t *testing.T) {
	nodes := safetext.Parse(`a &lt;b&gt; &amp;amp; \*not em\* &#x202E;x`, anyHost)
	if got := safetext.PlainText(nodes); got != `a <b> &amp; *not em* x` {
		t.Errorf("plain = %q", got)
	}
	if got := safetext.HTML(nodes); got != `<p>a &lt;b&gt; &amp;amp; *not em* x</p>` {
		t.Errorf("html = %q", got)
	}
}

// All three renderings of one answer: the tree as JSON, plain text, and HTML.
func TestTheThreeRenderers(t *testing.T) {
	source := "## Steps\n\n1. Open **Settings**\n2. Choose [Billing](https://acme.example/billing)\n   - then *save*\n\n> Note: `x < y`\n\n```\nline one\nline two\n```\nMail <help@acme.example>."
	nodes := safetext.Parse(source, anyHost)
	plain := safetext.PlainText(nodes)
	wantPlain := "Steps\n\n1. Open Settings\n2. Choose Billing (https://acme.example/billing)\n   - then save\n\n> Note: x < y\n\nline one\nline two\n\nMail help@acme.example."
	if plain != wantPlain {
		t.Errorf("plain:\n got %q\nwant %q", plain, wantPlain)
	}
	page := safetext.HTML(nodes)
	wantHTML := `<h3>Steps</h3><ol><li>Open <strong>Settings</strong></li><li>Choose <a href="https://acme.example/billing" rel="noopener noreferrer nofollow" target="_blank">Billing</a><ul><li>then <em>save</em></li></ul></li></ol>` +
		`<blockquote><p>Note: <code>x &lt; y</code></p></blockquote><pre><code>line one` + "\n" + `line two` + "\n" + `</code></pre>` +
		`<p>Mail <a href="mailto:help@acme.example" rel="noopener noreferrer nofollow" target="_blank">help@acme.example</a>.</p>`
	if page != wantHTML {
		t.Errorf("html:\n got %s\nwant %s", page, wantHTML)
	}
	var back []safetext.Node
	if err := json.Unmarshal([]byte(mustJSON(t, nodes)), &back); err != nil || safetext.HTML(back) != page {
		t.Errorf("the tree does not survive JSON: %v", err)
	}
	if safetext.MarkdownToHTML(source, anyHost) != page || safetext.MarkdownToText(source, anyHost) != plain {
		t.Error("the shorthands differ from Parse and render")
	}
}

// Validate refuses a tree no Parse could have produced: an unknown kind, a
// javascript: link, a heading above h3, markup fields on the wrong kind.
func TestValidateRefusesForeignTrees(t *testing.T) {
	bad := map[string][]safetext.Node{
		"unknown kind":     {{Kind: "script"}},
		"javascript link":  {{Kind: safetext.Link, Href: "javascript:alert(1)", Children: []safetext.Node{{Kind: safetext.Text, Text: "x"}}}},
		"off-policy host":  {{Kind: safetext.Link, Href: "https://evil.example/", Children: []safetext.Node{{Kind: safetext.Text, Text: "x"}}}},
		"h1":               {{Kind: safetext.Heading, Level: 1}},
		"text on a link":   {{Kind: safetext.Link, Href: "https://acme.example/", Text: "x"}},
		"children on text": {{Kind: safetext.Text, Text: "x", Children: []safetext.Node{{Kind: safetext.Text}}}},
		"bidi":             {{Kind: safetext.Text, Text: "a\u202Eb"}},
		"lang off a block": {{Kind: safetext.Code, Lang: "go"}},
		"odd lang":         {{Kind: safetext.CodeBlock, Lang: `go" onclick="x`}},
		"href on text":     {{Kind: safetext.Text, Href: "https://acme.example/"}},
		"non-item in list": {{Kind: safetext.List, Children: []safetext.Node{{Kind: safetext.Text, Text: "x"}}}},
		"ordered text":     {{Kind: safetext.Text, Ordered: true}},
	}
	policy := safetext.LinkPolicy{AllowHost: safetext.Hosts("acme.example")}
	for name, nodes := range bad {
		if err := safetext.Validate(nodes, policy); !errors.Is(err, safetext.ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
	deep := []safetext.Node{{Kind: safetext.Text, Text: "x"}}
	for range safetext.MaxDepth + 2 {
		deep = []safetext.Node{{Kind: safetext.Blockquote, Children: deep}}
	}
	if err := safetext.Validate(deep, policy); !errors.Is(err, safetext.ErrInvalid) {
		t.Errorf("a tree deeper than MaxDepth: %v", err)
	}
	// A hand-built tree with a bad link still renders without it.
	if page := safetext.HTML(bad["javascript link"]); page != "x" {
		t.Errorf("HTML of a javascript link = %q", page)
	}
}

// Nesting past MaxDepth is kept as text rather than recursed into, and
// enormous input is cut, so no answer can make the tree unbounded.
func TestDepthAndSizeAreBounded(t *testing.T) {
	source := strings.Repeat("> ", 200) + "deep **text**"
	nodes := safetext.Parse(source, anyHost)
	if depth(nodes) > safetext.MaxDepth {
		t.Errorf("depth %d", depth(nodes))
	}
	if err := safetext.Validate(nodes, anyHost); err != nil {
		t.Errorf("deep tree: %v", err)
	}
	if !strings.Contains(safetext.PlainText(nodes), "deep") {
		t.Errorf("deep content lost: %q", safetext.PlainText(nodes))
	}
	huge := safetext.Parse(strings.Repeat("word ", safetext.MaxSource), anyHost)
	if got := len(safetext.PlainText(huge)); got > safetext.MaxSource {
		t.Errorf("rendered %d bytes from input past MaxSource", got)
	}
	many := safetext.Parse(strings.Repeat("- *a*\n", 20000), anyHost)
	if err := safetext.Validate(many, anyHost); err != nil {
		t.Errorf("many nodes: %v", err)
	}
}

func TestCleanStripsControlAndBidi(t *testing.T) {
	in := "a\u202Eb\u2066c\u2069d\u200Fe\x00f\x1bg\r\nh\u2028i\tj\U000E0041k\uFEFFl\u200Dm\xff"
	if got, want := safetext.Clean(in), "abcdefg\nh\ni\tjkl\u200Dm\uFFFD"; got != want {
		t.Errorf("Clean = %q, want %q", got, want)
	}
	if got := safetext.CleanLine(" a\n\tb  c\u202E "); got != "a b c" {
		t.Errorf("CleanLine = %q", got)
	}
	if safetext.Truncate("héllo", 2) != "hé" || safetext.Truncate("ab", 5) != "ab" || safetext.Truncate("ab", 0) != "" {
		t.Error("Truncate counts bytes, not runes")
	}
}

func kinds(nodes []safetext.Node) []safetext.Kind {
	var out []safetext.Kind
	for _, n := range nodes {
		out = append(out, n.Kind)
		out = append(out, kinds(n.Children)...)
	}
	return out
}

func contains(list []safetext.Kind, kind safetext.Kind) bool {
	for _, k := range list {
		if k == kind {
			return true
		}
	}
	return false
}

func depth(nodes []safetext.Node) int {
	deepest := 0
	for _, n := range nodes {
		deepest = max(deepest, 1+depth(n.Children))
	}
	return deepest
}

type tag struct {
	name       string
	attributes []string
}

// tags reads the opening tags out of rendered HTML: the renderer's own
// output, so a small reader is enough to see every tag and attribute.
func tags(page string) []tag {
	var out []tag
	for i := 0; i < len(page); i++ {
		if page[i] != '<' || i+1 >= len(page) || page[i+1] == '/' {
			continue
		}
		end := strings.IndexByte(page[i:], '>')
		if end < 0 {
			out = append(out, tag{name: "unterminated"})
			break
		}
		fields := strings.Fields(page[i+1 : i+end])
		t := tag{name: fields[0]}
		inside := page[i+1+len(fields[0]) : i+end]
		for len(strings.TrimSpace(inside)) > 0 {
			inside = strings.TrimSpace(inside)
			eq := strings.IndexByte(inside, '=')
			if eq < 0 {
				t.attributes = append(t.attributes, inside)
				break
			}
			t.attributes = append(t.attributes, inside[:eq])
			rest := inside[eq+1:]
			if !strings.HasPrefix(rest, `"`) {
				t.attributes = append(t.attributes, "unquoted")
				break
			}
			close := strings.IndexByte(rest[1:], '"')
			if close < 0 {
				t.attributes = append(t.attributes, "unclosed")
				break
			}
			inside = rest[close+2:]
		}
		out = append(out, t)
		i += end
	}
	return out
}

func hrefs(page string) []string {
	var out []string
	for rest := page; ; {
		i := strings.Index(rest, `href="`)
		if i < 0 {
			return out
		}
		rest = rest[i+6:]
		end := strings.IndexByte(rest, '"')
		out = append(out, rest[:end])
		rest = rest[end:]
	}
}

// Whatever the input, Parse returns a tree Validate accepts and HTML emits
// none but its own tags. The seeds run with every go test; `go test -fuzz`
// searches further.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{"**a** *b* `c` [d](https://e.example)", "<script>x</script>", "> > > - [x](javascript:y)",
		"```\n<b>\n```", "![a](b)", "&#x3C;b&#x3E;", "1. a\n   - b\n     > c", "\\<a href=x>y</a>"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		nodes := safetext.Parse(source, anyHost)
		if err := safetext.Validate(nodes, anyHost); err != nil {
			t.Fatalf("%q: %v", source, err)
		}
		for _, tag := range tags(safetext.HTML(nodes)) {
			switch tag.name {
			case "p", "strong", "em", "code", "pre", "ul", "ol", "li", "blockquote", "h3", "h4", "h5", "h6", "a", "br":
			default:
				t.Fatalf("%q rendered <%s>", source, tag.name)
			}
		}
		_ = safetext.PlainText(nodes)
	})
}
