// Package parts is the closed set of things an agent's reply can show
// besides prose: a form, quick replies, a link card, an image and a diagram,
// with the prose itself as a text part.
//
// The rule the package exists to keep is that the server writes the parts.
// The model never writes a part, and nothing a client renders is parsed out of
// the model's text: a reply's text becomes a safetext tree, and anything
// richer is appended by a tool the application wrote, during the run, after
// the tool validated its arguments and built the part from records the
// application holds — a stored form, a help article read through its public
// predicate, a media item the tenant owns. So the model can ask for a form; it
// cannot draw one.
//
// Each part is a plain struct whose JSON names its type and version:
//
//	{"type":"choices","v":1,"options":["Billing","Something else"]}
//
// Unmarshal reads only the types and versions this package defines and
// refuses anything else, so a client or a stored row cannot smuggle in a part
// the server never made. Every string is capped, in runes, and stripped of
// control and bidirectional-override characters before it is written, so a
// label cannot spoof what it says. Validate checks a part without writing it.
//
// A tool appends parts with Append(ctx, part); ai.Client's Run, Stream and
// Resume collect them and return them in ai.Response.Parts, after a text part
// holding the model's answer. URLs in a link card or an image, and links in
// that text, must pass the Policy the application put in the context with
// WithPolicy — with none, no absolute URL is accepted.
package parts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"lemmego.org/ai/safetext"
)

// Version is the version every part is written with and the only one read.
const Version = 1

// Type is the closed set of part types.
type Type string

const (
	TypeText     Type = "text"
	TypeForm     Type = "form"
	TypeChoices  Type = "choices"
	TypeLinkCard Type = "link_card"
	TypeImage    Type = "image"
	TypeDiagram  Type = "diagram"
)

// Caps, counted in runes after cleaning.
const (
	MaxText        = 32000
	MaxTitle       = 80
	MaxLabel       = 80
	MaxPurpose     = 200
	MaxAlt         = 200
	MaxDescription = 300
	MaxChoice      = 60
	MaxChoices     = 6
	MaxFields      = 6
	MaxOptions     = 12
	MaxOption      = 60
	MaxKey         = 40
	MaxID          = 128
	MaxToken       = 128
	MaxURL         = 2048
	MaxDiagram     = 5000
	MaxDimension   = 10000
	// MaxParts is the most parts one reply holds, its text part included.
	MaxParts = 16
)

// ErrInvalid is wrapped by every validation failure.
var ErrInvalid = errors.New("parts: invalid part")

// Part is one of the types this package defines; nothing else implements it.
type Part interface {
	// Type names the part in its JSON.
	Type() Type
	// Validate checks the part as it will be written: after cleaning, every
	// cap and every required field.
	Validate() error
	isPart()
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// --- text -------------------------------------------------------------------

// Text is the model's own words: markdown in the safetext subset. Nodes is
// the parsed tree a client renders; Render fills it under a link policy, and
// ai's run fills it with the context's Policy.
type Text struct {
	Text  string          `json:"text"`
	Nodes []safetext.Node `json:"nodes,omitempty"`
}

// NewText is a text part for s, cleaned and cut to MaxText runes.
func NewText(s string) Text {
	return Text{Text: safetext.Truncate(safetext.Clean(s), MaxText)}
}

// Render returns the part with its tree parsed under policy.
func (t Text) Render(policy safetext.LinkPolicy) Text {
	t = t.clean()
	t.Nodes = safetext.Parse(t.Text, policy)
	return t
}

func (Text) Type() Type { return TypeText }
func (Text) isPart()    {}

func (t Text) clean() Text {
	t.Text = safetext.Clean(t.Text)
	return t
}

func (t Text) Validate() error {
	t = t.clean()
	if strings.TrimSpace(t.Text) == "" {
		return invalid("text is empty")
	}
	if safetext.Len(t.Text) > MaxText {
		return invalid("text is longer than %d characters", MaxText)
	}
	if err := safetext.Validate(t.Nodes, safetext.LinkPolicy{}); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// --- form -------------------------------------------------------------------

// FieldKind is the closed set of form fields. There is no password, secret,
// card or file kind, and no hidden one: what a form can ask for is limited
// here, not by what a prompt says.
type FieldKind string

const (
	FieldText     FieldKind = "text"
	FieldTextarea FieldKind = "textarea"
	FieldEmail    FieldKind = "email"
	FieldPhone    FieldKind = "phone"
	FieldURL      FieldKind = "url"
	FieldNumber   FieldKind = "number"
	FieldDate     FieldKind = "date"
	FieldSelect   FieldKind = "select"
	FieldRadio    FieldKind = "radio"
	FieldCheckbox FieldKind = "checkbox"
)

// FieldKinds lists every kind, in the order a reader meets them.
var FieldKinds = []FieldKind{FieldText, FieldTextarea, FieldEmail, FieldPhone, FieldURL, FieldNumber, FieldDate, FieldSelect, FieldRadio, FieldCheckbox}

// Valid reports whether k is one of FieldKinds.
func (k FieldKind) Valid() bool {
	for _, kind := range FieldKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// HasOptions reports whether a field of this kind chooses from options.
func (k FieldKind) HasOptions() bool { return k == FieldSelect || k == FieldRadio }

// FormStatus is a stored form's state.
type FormStatus string

const (
	FormPending   FormStatus = "pending"
	FormSubmitted FormStatus = "submitted"
	FormExpired   FormStatus = "expired"
	FormCancelled FormStatus = "cancelled"
)

// Valid reports whether s is one of the four statuses.
func (s FormStatus) Valid() bool {
	return s == FormPending || s == FormSubmitted || s == FormExpired || s == FormCancelled
}

// Form points at a form the server stored; ai/forms builds it. It carries
// what a client needs to draw the form and submit it — the fields' keys,
// kinds, labels and options, and the one-time token — and never a value:
// the model cannot pre-fill a field.
type Form struct {
	FormID    string      `json:"form_id"`
	Title     string      `json:"title,omitempty"`
	Purpose   string      `json:"purpose"`
	Fields    []FormField `json:"fields"`
	Status    FormStatus  `json:"status"`
	ExpiresAt time.Time   `json:"expires_at"`
	// Token is the submit token, shown to the client that may answer the
	// form and to nobody else. Leave it out of a part shown to anyone but
	// the person asked.
	Token string `json:"token,omitempty"`
}

// FormField describes one field: what a client draws, and what ai/forms
// checks an answer against. It has no default value, by design.
type FormField struct {
	Key      string    `json:"key"`
	Kind     FieldKind `json:"kind"`
	Label    string    `json:"label"`
	Required bool      `json:"required,omitempty"`
	// Options are a select's or a radio's choices, and nothing else's.
	Options []string `json:"options,omitempty"`
	// Min and Max bound a number.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// Earliest and Latest bound a date, as YYYY-MM-DD.
	Earliest string `json:"earliest,omitempty"`
	Latest   string `json:"latest,omitempty"`
}

// DateLayout is how a date field's bounds and answers are written.
const DateLayout = "2006-01-02"

// checkBounds checks a field's number and date bounds: only on their kinds,
// finite, in order, and dates written as DateLayout.
func checkBounds(field FormField) error {
	if field.Kind != FieldNumber && (field.Min != nil || field.Max != nil) {
		return invalid("field %q of kind %s cannot have min or max", field.Key, field.Kind)
	}
	if field.Kind != FieldDate && (field.Earliest != "" || field.Latest != "") {
		return invalid("field %q of kind %s cannot have earliest or latest", field.Key, field.Kind)
	}
	for _, bound := range []*float64{field.Min, field.Max} {
		if bound != nil && (math.IsNaN(*bound) || math.IsInf(*bound, 0)) {
			return invalid("field %q has a bound that is not a finite number", field.Key)
		}
	}
	if field.Min != nil && field.Max != nil && *field.Min > *field.Max {
		return invalid("field %q has min above max", field.Key)
	}
	var earliest, latest time.Time
	var err error
	if field.Earliest != "" {
		if earliest, err = time.Parse(DateLayout, field.Earliest); err != nil {
			return invalid("field %q: earliest %q is not YYYY-MM-DD", field.Key, field.Earliest)
		}
	}
	if field.Latest != "" {
		if latest, err = time.Parse(DateLayout, field.Latest); err != nil {
			return invalid("field %q: latest %q is not YYYY-MM-DD", field.Key, field.Latest)
		}
	}
	if !earliest.IsZero() && !latest.IsZero() && earliest.After(latest) {
		return invalid("field %q has earliest after latest", field.Key)
	}
	return nil
}

func (Form) Type() Type { return TypeForm }
func (Form) isPart()    {}

func (f Form) clean() Form {
	f.Title, f.Purpose = safetext.CleanLine(f.Title), safetext.CleanLine(f.Purpose)
	fields := make([]FormField, len(f.Fields))
	for i, field := range f.Fields {
		field.Label = safetext.CleanLine(field.Label)
		options := make([]string, len(field.Options))
		for j, option := range field.Options {
			options[j] = safetext.CleanLine(option)
		}
		if field.Options == nil {
			options = nil
		}
		field.Options = options
		fields[i] = field
	}
	if f.Fields == nil {
		fields = nil
	}
	f.Fields = fields
	return f
}

func (f Form) Validate() error {
	f = f.clean()
	if err := checkID("form_id", f.FormID); err != nil {
		return err
	}
	if err := checkLine("title", f.Title, MaxTitle, false); err != nil {
		return err
	}
	if err := checkLine("purpose", f.Purpose, MaxPurpose, true); err != nil {
		return err
	}
	if !f.Status.Valid() {
		return invalid("form status %q is not pending, submitted, expired or cancelled", f.Status)
	}
	if f.ExpiresAt.IsZero() {
		return invalid("form needs its expiry")
	}
	if len(f.Token) > MaxToken || !isToken(f.Token) {
		return invalid("form token holds characters outside base64url")
	}
	if len(f.Fields) == 0 || len(f.Fields) > MaxFields {
		return invalid("a form has 1 to %d fields, not %d", MaxFields, len(f.Fields))
	}
	seen := map[string]bool{}
	for _, field := range f.Fields {
		if !ValidKey(field.Key) {
			return invalid("field key %q must be 1 to %d of a-z, 0-9 and _, starting with a letter", field.Key, MaxKey)
		}
		if seen[field.Key] {
			return invalid("field key %q appears twice", field.Key)
		}
		seen[field.Key] = true
		if !field.Kind.Valid() {
			return invalid("field %q has kind %q, which is not one of the form kinds", field.Key, field.Kind)
		}
		if err := checkLine("label of "+field.Key, field.Label, MaxLabel, true); err != nil {
			return err
		}
		if field.Kind.HasOptions() {
			if err := checkOptions(field.Key, field.Options, MaxOptions, MaxOption); err != nil {
				return err
			}
		} else if len(field.Options) > 0 {
			return invalid("field %q of kind %s cannot have options", field.Key, field.Kind)
		}
		if err := checkBounds(field); err != nil {
			return err
		}
	}
	return nil
}

// ValidKey reports whether key is a form field key: 1 to MaxKey of a-z, 0-9
// and _, starting with a letter.
func ValidKey(key string) bool {
	if key == "" || len(key) > MaxKey || key[0] < 'a' || key[0] > 'z' {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// --- choices ----------------------------------------------------------------

// Choices are quick replies. A client sends the chosen label as the
// person's own message; a choice is never a URL or an action.
type Choices struct {
	Options []string `json:"options"`
}

// NewChoices is a choices part, cleaned and validated.
func NewChoices(options ...string) (Choices, error) {
	c := Choices{Options: options}.clean()
	return c, c.Validate()
}

func (Choices) Type() Type { return TypeChoices }
func (Choices) isPart()    {}

func (c Choices) clean() Choices {
	options := make([]string, len(c.Options))
	for i, option := range c.Options {
		options[i] = safetext.CleanLine(option)
	}
	c.Options = options
	return c
}

func (c Choices) Validate() error {
	c = c.clean()
	return checkOptions("choices", c.Options, MaxChoices, MaxChoice)
}

// --- link card --------------------------------------------------------------

// Ref names the record a link card or an image stands for, so a reader can
// tell what the server resolved: a help article, a changelog entry.
type Ref struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// LinkCard is a link the application resolved from a record it holds,
// never from a URL the model wrote. Its URL must pass the context's Policy
// when a tool appends it.
type LinkCard struct {
	Ref         Ref    `json:"ref"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
}

func (LinkCard) Type() Type { return TypeLinkCard }
func (LinkCard) isPart()    {}

func (l LinkCard) clean() LinkCard {
	l.Title, l.Description = safetext.CleanLine(l.Title), safetext.CleanLine(l.Description)
	l.URL = strings.TrimSpace(l.URL)
	return l
}

func (l LinkCard) Validate() error {
	l = l.clean()
	if err := checkRef(l.Ref); err != nil {
		return err
	}
	if err := checkLine("title", l.Title, MaxTitle, true); err != nil {
		return err
	}
	if err := checkLine("description", l.Description, MaxDescription, false); err != nil {
		return err
	}
	if _, err := checkURL("url", l.URL, false); err != nil {
		return err
	}
	return nil
}

// --- image ------------------------------------------------------------------

// Image is a media item the application owns, referenced by its ID; Src, if
// set, is the application's own URL for it — a signed media link — and must
// pass the context's Policy, or be a path on the application's own host.
type Image struct {
	MediaID string `json:"media_id"`
	Alt     string `json:"alt"`
	Src     string `json:"src,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

func (Image) Type() Type { return TypeImage }
func (Image) isPart()    {}

func (i Image) clean() Image {
	i.Alt, i.Src = safetext.CleanLine(i.Alt), strings.TrimSpace(i.Src)
	return i
}

func (i Image) Validate() error {
	i = i.clean()
	if err := checkID("media_id", i.MediaID); err != nil {
		return err
	}
	if err := checkLine("alt", i.Alt, MaxAlt, false); err != nil {
		return err
	}
	if i.Src != "" {
		if _, err := checkURL("src", i.Src, true); err != nil {
			return err
		}
	}
	if i.Width < 0 || i.Height < 0 || i.Width > MaxDimension || i.Height > MaxDimension {
		return invalid("image dimensions must be between 0 and %d", MaxDimension)
	}
	return nil
}

// --- shared checks ----------------------------------------------------------

func checkLine(name, value string, limit int, required bool) error {
	if required && value == "" {
		return invalid("%s is required", name)
	}
	if n := safetext.Len(value); n > limit {
		return invalid("%s is %d characters, more than %d", name, n, limit)
	}
	return nil
}

func checkOptions(name string, options []string, most, longest int) error {
	if len(options) == 0 || len(options) > most {
		return invalid("%s needs 1 to %d options, not %d", name, most, len(options))
	}
	seen := map[string]bool{}
	for _, option := range options {
		if err := checkLine("an option of "+name, option, longest, true); err != nil {
			return err
		}
		folded := strings.ToLower(option)
		if seen[folded] {
			return invalid("%s lists %q twice", name, option)
		}
		seen[folded] = true
	}
	return nil
}

// checkID accepts an opaque identifier: 1 to MaxID of letters, digits and
// - _ . : — a UUID, a ULID, a numeric key.
func checkID(name, id string) error {
	if id == "" || len(id) > MaxID {
		return invalid("%s must be 1 to %d characters", name, MaxID)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':') {
			return invalid("%s %q holds characters outside letters, digits and -_.:", name, id)
		}
	}
	return nil
}

func checkRef(ref Ref) error {
	if !ValidKey(ref.Kind) {
		return invalid("ref kind %q must be a-z, 0-9 and _", ref.Kind)
	}
	return checkID("ref id", ref.ID)
}

func isToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// checkURL accepts an absolute http or https URL with no credentials in it,
// or, when relative is true, a path on the application's own host ("/media/1",
// never "//elsewhere"). It returns the host to judge, "" for a path.
func checkURL(name, raw string, relative bool) (string, error) {
	if raw == "" {
		return "", invalid("%s is required", name)
	}
	if len(raw) > MaxURL {
		return "", invalid("%s is longer than %d bytes", name, MaxURL)
	}
	if relative && strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\\ \t\n") {
		return "", nil
	}
	href, ok := safetext.LinkPolicy{}.CheckLink(raw)
	if !ok || !(strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://")) {
		return "", invalid("%s %q is not an absolute http or https URL without credentials", name, raw)
	}
	host := href[strings.Index(href, "//")+2:]
	if end := strings.IndexAny(host, "/?#"); end >= 0 {
		host = host[:end]
	}
	if colon := strings.LastIndexByte(host, ':'); colon >= 0 && !strings.HasSuffix(host, "]") {
		host = host[:colon]
	}
	return strings.Trim(host, "[]"), nil
}

// --- JSON -------------------------------------------------------------------

type header struct {
	Type Type `json:"type"`
	V    int  `json:"v"`
}

// The wire types are the parts without their methods, so encoding one does
// not call MarshalJSON again.
type (
	textWire     Text
	formWire     Form
	choicesWire  Choices
	linkCardWire LinkCard
	imageWire    Image
	diagramWire  Diagram
)

func (t Text) MarshalJSON() ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return encode(TypeText, textWire(t.clean()))
}

func (f Form) MarshalJSON() ([]byte, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	f = f.clean()
	f.ExpiresAt = f.ExpiresAt.UTC()
	return encode(TypeForm, formWire(f))
}

func (c Choices) MarshalJSON() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return encode(TypeChoices, choicesWire(c.clean()))
}

func (l LinkCard) MarshalJSON() ([]byte, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return encode(TypeLinkCard, linkCardWire(l.clean()))
}

func (i Image) MarshalJSON() ([]byte, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	return encode(TypeImage, imageWire(i.clean()))
}

func (d Diagram) MarshalJSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return encode(TypeDiagram, diagramWire(d.clean()))
}

// encode writes the header's two keys first, then the part's own fields.
func encode(t Type, value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	head, _ := json.Marshal(header{t, Version})
	if len(body) <= 2 {
		return head, nil
	}
	return append(append(head[:len(head)-1], ','), body[1:]...), nil
}

// List is a reply's parts in order. It marshals as a JSON array and
// unmarshals strictly, as Unmarshal does.
type List []Part

func (l List) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]Part(l))
}

func (l *List) UnmarshalJSON(data []byte) error {
	parsed, err := Unmarshal(data)
	if err != nil {
		return err
	}
	*l = parsed
	return nil
}

// Unmarshal reads a JSON array of parts. It refuses a type or a version
// this package does not define, a key a part does not have, more than
// MaxParts parts, and any part that does not validate; every string is
// cleaned as it is read.
func Unmarshal(data []byte) (List, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, invalid("parts must be a JSON array: %v", err)
	}
	if len(raws) > MaxParts {
		return nil, invalid("%d parts, more than %d", len(raws), MaxParts)
	}
	list := make(List, 0, len(raws))
	for i, raw := range raws {
		part, err := UnmarshalPart(raw)
		if err != nil {
			return nil, fmt.Errorf("part %d: %w", i, err)
		}
		list = append(list, part)
	}
	return list, nil
}

// UnmarshalPart reads one part, as Unmarshal reads each.
func UnmarshalPart(data []byte) (Part, error) {
	var head header
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, invalid("a part must be a JSON object: %v", err)
	}
	if head.V != Version {
		return nil, invalid("version %d is not %d", head.V, Version)
	}
	var part Part
	var err error
	switch head.Type {
	case TypeText:
		var w textWire
		err = strict(data, &w)
		part = Text(w)
	case TypeForm:
		var w formWire
		err = strict(data, &w)
		part = Form(w)
	case TypeChoices:
		var w choicesWire
		err = strict(data, &w)
		part = Choices(w)
	case TypeLinkCard:
		var w linkCardWire
		err = strict(data, &w)
		part = LinkCard(w)
	case TypeImage:
		var w imageWire
		err = strict(data, &w)
		part = Image(w)
	case TypeDiagram:
		var w diagramWire
		err = strict(data, &w)
		part = Diagram(w)
	default:
		return nil, invalid("unknown part type %q", head.Type)
	}
	if err != nil {
		return nil, err
	}
	if err := part.Validate(); err != nil {
		return nil, err
	}
	return cleanPart(part), nil
}

// strict decodes a part's own fields into wire, refusing any key it does
// not have: the object less its type and v.
func strict(data []byte, wire any) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return invalid("%v", err)
	}
	delete(fields, "type")
	delete(fields, "v")
	rest, err := json.Marshal(fields)
	if err != nil {
		return invalid("%v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(rest))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(wire); err != nil {
		return invalid("%v", err)
	}
	return nil
}

func cleanPart(p Part) Part {
	switch v := p.(type) {
	case Text:
		return v.clean()
	case Form:
		return v.clean()
	case Choices:
		return v.clean()
	case LinkCard:
		return v.clean()
	case Image:
		return v.clean()
	case Diagram:
		return v.clean()
	}
	return p
}
