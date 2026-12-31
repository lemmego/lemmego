package parts

import (
	"regexp"
	"strings"

	"lemmego.org/ai/safetext"
)

// Diagram is mermaid source for a client to draw. It is validated, not
// trusted: the client draws it with mermaid's strictest security level, and
// Validate refuses before that what could change how mermaid runs or make
// the picture do anything — a directive or front matter that reconfigures
// it, a click, link or href binding, a call into script, an HTML tag that
// carries one — along with any diagram type not on DiagramKinds and any
// source over MaxDiagram runes.
type Diagram struct {
	// Syntax is always "mermaid".
	Syntax string `json:"syntax"`
	// Kind is the diagram's type, its first keyword: "flowchart",
	// "sequenceDiagram" and the others on DiagramKinds.
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Alt    string `json:"alt"`
}

// DiagramKinds are the mermaid diagram types a Diagram may be.
var DiagramKinds = []string{"flowchart", "graph", "sequenceDiagram", "stateDiagram", "stateDiagram-v2", "classDiagram", "erDiagram", "journey", "timeline", "pie", "gantt"}

// NewDiagram is a diagram part for source, its kind read from its first
// keyword, cleaned and validated. The error says what was refused, in words
// a model can act on.
func NewDiagram(source, alt string) (Diagram, error) {
	source = safetext.Clean(source)
	d := Diagram{Syntax: "mermaid", Kind: diagramKind(source), Source: source, Alt: alt}.clean()
	return d, d.Validate()
}

func (Diagram) Type() Type { return TypeDiagram }
func (Diagram) isPart()    {}

func (d Diagram) clean() Diagram {
	d.Source = strings.TrimSpace(safetext.Clean(d.Source))
	d.Alt = safetext.CleanLine(d.Alt)
	return d
}

var (
	// A statement that binds an interaction: click, link and links, at the
	// start of a line or after a semicolon.
	diagramBinding = regexp.MustCompile(`(?im)(^|;)\s*(click|links?)\s`)
	diagramHref    = regexp.MustCompile(`(?i)\bhref\b`)
	diagramCall    = regexp.MustCompile(`(?i)\bcall\s+[\w$.]+\s*\(`)
	diagramScript  = regexp.MustCompile(`(?i)javascript\s*:`)
	diagramTag     = regexp.MustCompile(`(?i)<\s*/?\s*(script|iframe|img|image|svg|foreignobject|a|style|object|embed|link|meta|form|input|base|use|animate|set)\b`)
)

func (d Diagram) Validate() error {
	d = d.clean()
	if d.Syntax != "mermaid" {
		return invalid("diagram syntax %q is not mermaid", d.Syntax)
	}
	if d.Source == "" {
		return invalid("diagram source is empty")
	}
	if n := safetext.Len(d.Source); n > MaxDiagram {
		return invalid("diagram source is %d characters, more than %d", n, MaxDiagram)
	}
	if err := checkLine("alt", d.Alt, MaxAlt, false); err != nil {
		return err
	}
	if !validDiagramKind(d.Kind) {
		return invalid("diagram type %q is not one of %s", d.Kind, strings.Join(DiagramKinds, ", "))
	}
	if got := diagramKind(d.Source); got != d.Kind {
		return invalid("diagram kind %q does not match its source, which starts %q", d.Kind, got)
	}
	switch {
	case strings.Contains(d.Source, "%%{"):
		return invalid("diagram directives (%%%%{init} and the like) are refused: remove them")
	case strings.HasPrefix(d.Source, "---"):
		return invalid("diagram front matter is refused: remove the --- block")
	case diagramBinding.MatchString(d.Source):
		return invalid("click and link statements are refused: diagrams here are pictures, not controls")
	case diagramHref.MatchString(d.Source):
		return invalid("href is refused in a diagram")
	case diagramCall.MatchString(d.Source):
		return invalid("call is refused in a diagram")
	case diagramScript.MatchString(d.Source):
		return invalid("javascript: is refused in a diagram")
	case diagramTag.MatchString(d.Source):
		return invalid("HTML tags are refused in a diagram")
	}
	return nil
}

func validDiagramKind(kind string) bool {
	for _, k := range DiagramKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// diagramKind is the first word of the first line that is not blank or a
// %% comment.
func diagramKind(source string) string {
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") && !strings.HasPrefix(line, "%%{") {
			continue
		}
		if fields := strings.Fields(line); len(fields) > 0 {
			return strings.TrimSuffix(fields[0], ";")
		}
	}
	return ""
}
