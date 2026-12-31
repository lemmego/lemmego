package forms

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lemmego.org/ai/parts"
	"lemmego.org/ai/safetext"
)

// Kind is a field's kind: one of parts.FieldKinds. There is no password,
// secret, card, file or hidden kind.
type Kind = parts.FieldKind

// The field kinds, as parts names them.
const (
	Text     = parts.FieldText
	Textarea = parts.FieldTextarea
	Email    = parts.FieldEmail
	Phone    = parts.FieldPhone
	URL      = parts.FieldURL
	Number   = parts.FieldNumber
	Date     = parts.FieldDate
	Select   = parts.FieldSelect
	Radio    = parts.FieldRadio
	Checkbox = parts.FieldCheckbox
)

// Field is one field of a form, exactly as a client is shown it: key, kind,
// label, whether it is required, and a select's or radio's options, a
// number's or a date's bounds. There is no default value.
type Field = parts.FormField

// Schema is what a form asks and why.
type Schema struct {
	// Title is an optional heading, up to parts.MaxTitle runes.
	Title string `json:"title,omitempty"`
	// Purpose says why the form asks, shown as "why we're asking": 1 to
	// parts.MaxPurpose runes.
	Purpose string `json:"purpose"`
	// Fields are 1 to parts.MaxFields fields.
	Fields []Field `json:"fields"`
}

// Limits on answers, in runes after cleaning.
const (
	MaxText     = 200
	MaxTextarea = 2000
	MaxEmail    = 254
	MaxPhone    = 32
	MaxURL      = 500
	// MaxNumber bounds a number field that names no bounds of its own.
	MaxNumber = 1e15
	// MaxAnswers is the largest submission read, in bytes of JSON.
	MaxAnswers = 64 << 10
)

// The dates a date field accepts when it names no bounds of its own.
var (
	EarliestDate = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	LatestDate   = time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC)
)

var (
	// ErrInvalid means the form itself is malformed: a kind, a cap, a
	// duplicated key, an option list. *Error carries the field and reason.
	ErrInvalid = errors.New("forms: invalid form")
	// ErrDenied means the form asks for something never asked for here — a
	// password, a code, card or bank details — by a key, a label, an option,
	// the title or the purpose. Relay it as "I can't ask for that here".
	ErrDenied = errors.New("forms: the form asks for something that is never asked for here")
	// ErrAnswers means a submission does not fit its form: an unknown key, a
	// wrong kind of value, a value too long, a required field missing.
	ErrAnswers = errors.New("forms: the answers do not fit the form")
)

// Error is a refusal naming the field it is about ("" for the form as a
// whole) and why. It wraps ErrInvalid, ErrDenied or ErrAnswers.
type Error struct {
	Err    error
	Field  string
	Reason string
}

func (e *Error) Error() string {
	if e.Field == "" {
		return e.Err.Error() + ": " + e.Reason
	}
	return e.Err.Error() + ": " + e.Field + ": " + e.Reason
}

func (e *Error) Unwrap() error { return e.Err }

func refuse(err error, field, format string, args ...any) error {
	return &Error{Err: err, Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Policy is what an application allows a form to ask. Every form passes
// DefaultDenyWords whatever the policy says; a policy adds to it.
type Policy struct {
	// DenyWords are more words and phrases no key, label, option, title or
	// purpose may contain — other languages, product terms. They are
	// matched as Normalise reads them.
	DenyWords []string
	// DenyLabel refuses what the words cannot express. It is called with
	// each field's key and label, and with an empty key for the title, the
	// purpose and each option; true refuses the form with ErrDenied.
	DenyLabel func(key, label string) bool
	// Catalogue, when set, is every field a form may ask for. A requested
	// field must name a catalogue key, and takes its kind, label, options
	// and bounds from the catalogue rather than from the request — the
	// strongest form of the policy, since a model then chooses only which
	// of the application's fields to ask. Required is still the request's.
	Catalogue []Field
}

// DefaultDenyWords are always refused: what a support form must never ask
// for, in English. An application adds its own languages in Policy.DenyWords.
var DefaultDenyWords = []string{
	"password", "passwd", "pwd", "passcode", "passphrase", "pin", "pin code", "otp", "one time code", "one time password",
	"2fa", "mfa", "two factor", "verification code", "security code", "auth code", "authentication code", "sms code",
	"cvv", "cvv2", "cvc", "csc", "card number", "credit card", "debit card", "card security", "card verification",
	"iban", "routing number", "sort code", "account number", "bank account", "swift code", "bic code",
	"ssn", "social security", "national id", "national insurance", "passport", "tax id",
	"seed phrase", "recovery phrase", "recovery code", "backup code", "mnemonic", "private key", "secret key", "api key",
	"access key", "secret", "token", "credentials", "security question", "maiden name",
}

var (
	emailInText = regexp.MustCompile(`[^\s@<>()]+@[^\s@<>()]+\.[^\s@<>()]+`)
	urlInText   = regexp.MustCompile(`(?i)(://|\bwww\.)`)
)

// Check validates a schema under policy and returns it as it will be
// stored: cleaned, and, with a catalogue, with the catalogue's fields. It
// refuses with ErrInvalid or ErrDenied, as *Error.
func (p Policy) Check(schema Schema) (Schema, error) {
	schema.Title = safetext.CleanLine(schema.Title)
	schema.Purpose = safetext.CleanLine(schema.Purpose)
	if schema.Purpose == "" {
		return Schema{}, refuse(ErrInvalid, "", "a form needs a purpose saying why it asks")
	}
	if len(schema.Fields) == 0 || len(schema.Fields) > parts.MaxFields {
		return Schema{}, refuse(ErrInvalid, "", "a form has 1 to %d fields, not %d", parts.MaxFields, len(schema.Fields))
	}
	fields := make([]Field, len(schema.Fields))
	for i, field := range schema.Fields {
		if len(p.Catalogue) > 0 {
			entry, ok := p.catalogued(field.Key)
			if !ok {
				return Schema{}, refuse(ErrDenied, field.Key, "only the application's catalogue fields may be asked for")
			}
			entry.Required = field.Required
			field = entry
		}
		field.Label = safetext.CleanLine(field.Label)
		if field.Options != nil {
			options := make([]string, len(field.Options))
			for j, option := range field.Options {
				options[j] = safetext.CleanLine(option)
			}
			field.Options = options
		}
		fields[i] = field
	}
	schema.Fields = fields
	if err := p.deny(schema); err != nil {
		return Schema{}, err
	}
	if err := (parts.Form{FormID: "check", Title: schema.Title, Purpose: schema.Purpose, Fields: schema.Fields,
		Status: parts.FormPending, ExpiresAt: time.Unix(1, 0)}).Validate(); err != nil {
		return Schema{}, refuse(ErrInvalid, "", "%s", strings.TrimPrefix(err.Error(), parts.ErrInvalid.Error()+": "))
	}
	for _, field := range schema.Fields {
		if err := checkFieldBounds(field); err != nil {
			return Schema{}, err
		}
	}
	return schema, nil
}

func (p Policy) catalogued(key string) (Field, bool) {
	for _, field := range p.Catalogue {
		if field.Key == key {
			field.Options = append([]string(nil), field.Options...)
			return field, true
		}
	}
	return Field{}, false
}

// deny applies the deny-list and DenyLabel to every string a form shows,
// and refuses an address or a link written into one: a form asks, it never
// tells the person what to answer ("confirm your email is ...").
func (p Policy) deny(schema Schema) error {
	words := compileWords(DefaultDenyWords, p.DenyWords)
	check := func(field, key, text string) error {
		for _, s := range []string{key, text} {
			if s != "" && words.match(s) {
				return refuse(ErrDenied, field, "%q asks for something never asked for here", s)
			}
		}
		if p.DenyLabel != nil && p.DenyLabel(key, text) {
			return refuse(ErrDenied, field, "%q asks for something never asked for here", text)
		}
		if emailInText.MatchString(text) || urlInText.MatchString(text) {
			return refuse(ErrInvalid, field, "%q writes an address or a link into the form; a form only asks", text)
		}
		return nil
	}
	if err := check("", "", schema.Title); err != nil {
		return err
	}
	if err := check("", "", schema.Purpose); err != nil {
		return err
	}
	for _, field := range schema.Fields {
		if err := check(field.Key, field.Key, field.Label); err != nil {
			return err
		}
		for _, option := range field.Options {
			if err := check(field.Key, "", option); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkFieldBounds(field Field) error {
	if field.Kind == Number {
		for _, bound := range []*float64{field.Min, field.Max} {
			if bound != nil && math.Abs(*bound) > MaxNumber {
				return refuse(ErrInvalid, field.Key, "a bound is beyond ±%g", MaxNumber)
			}
		}
	}
	if field.Kind == Date {
		for _, bound := range []string{field.Earliest, field.Latest} {
			if bound == "" {
				continue
			}
			at, _ := time.Parse(parts.DateLayout, bound)
			if at.Before(EarliestDate) || at.After(LatestDate) {
				return refuse(ErrInvalid, field.Key, "date bound %s is outside %s to %s", bound, EarliestDate.Format(parts.DateLayout), LatestDate.Format(parts.DateLayout))
			}
		}
	}
	return nil
}

// --- the deny-list ----------------------------------------------------------

// Normalise is how the deny-list reads text: compatibility forms folded
// ("ｐａｓｓｗｏｒｄ" is "password"), accents dropped, lower case, common
// look-alike letters from other scripts read as Latin, and every run of
// anything but letters and digits one space.
func Normalise(s string) string {
	var b strings.Builder
	space := true
	for _, r := range foldCompatibility(safetext.Clean(s)) {
		if mapped, ok := lookalikes[r]; ok {
			r = mapped
		}
		r = toLower(r)
		if isLetterOrDigit(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// leet reads digits and symbols that stand in for letters as those letters.
var leet = strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "@", "a", "$", "s", "!", "i")

type wordList [][]string

func compileWords(lists ...[]string) wordList {
	var words wordList
	for _, list := range lists {
		for _, word := range list {
			if tokens := strings.Fields(Normalise(word)); len(tokens) > 0 {
				words = append(words, tokens)
			}
		}
	}
	return words
}

// match reports whether text holds a word: as consecutive tokens; written
// together or split ("pass word", "p a s s w o r d") for a word of six
// letters or more; and inside a longer token ("userpassword") for one of
// eight or more. Digits read as letters ("p4ssw0rd") count too. "Login"
// counts only beside a credential word (loginCredential).
func (w wordList) match(text string) bool {
	plain := strings.Fields(Normalise(text))
	swapped := strings.Fields(Normalise(leet.Replace(strings.ToLower(text))))
	for _, tokens := range [][]string{plain, swapped} {
		if loginCredential(tokens) {
			return true
		}
		for _, word := range w {
			if hasRun(tokens, word) {
				return true
			}
			joined := strings.Join(word, "")
			if len(joined) < 6 {
				continue
			}
			for i := range tokens {
				together := ""
				for j := i; j < len(tokens) && j < i+len(joined); j++ {
					together += tokens[j]
					if together == joined || len(joined) >= 8 && strings.Contains(together, joined) {
						return true
					}
					if len(together) > len(joined)+16 {
						break
					}
				}
			}
		}
	}
	return false
}

// credentialSecrets are the words that make "login" a request for a
// credential when they appear beside it, in either order: "login password",
// "login code", "the PIN you log in with". "Login" alone — "login email",
// "the email you log in with" — is an ordinary support question.
var credentialSecrets = map[string]bool{"password": true, "pass": true, "pin": true, "code": true, "otp": true}

// loginCredential reports whether tokens name a login, as "login" or "log
// in", together with one of credentialSecrets.
func loginCredential(tokens []string) bool {
	login, secret := false, false
	for i, token := range tokens {
		if token == "login" || token == "log" && i+1 < len(tokens) && tokens[i+1] == "in" {
			login = true
		}
		if credentialSecrets[token] {
			secret = true
		}
	}
	return login && secret
}

func hasRun(tokens, word []string) bool {
	for i := 0; i+len(word) <= len(tokens); i++ {
		match := true
		for j := range word {
			if tokens[i+j] != word[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// --- answers ----------------------------------------------------------------

// Check reads a submission strictly against the schema and returns each
// answered field's value as text: a number as written by strconv, a
// checkbox as "true" or "false", a date as YYYY-MM-DD, every string
// cleaned of control and bidirectional characters. A key the form does not
// have, a key given twice, a value of the wrong JSON type or over its
// limit, an option the form does not list, and a required field left
// empty are refused with ErrAnswers, as *Error.
func (s Schema) Check(answers json.RawMessage) (map[string]string, error) {
	if len(answers) > MaxAnswers {
		return nil, refuse(ErrAnswers, "", "the answers are larger than %d bytes", MaxAnswers)
	}
	raw, err := strictObject(answers)
	if err != nil {
		return nil, err
	}
	known := make(map[string]Field, len(s.Fields))
	for _, field := range s.Fields {
		known[field.Key] = field
	}
	for key := range raw {
		if _, ok := known[key]; !ok {
			return nil, refuse(ErrAnswers, key, "the form has no such field")
		}
	}
	values := make(map[string]string, len(s.Fields))
	for _, field := range s.Fields {
		value, present, err := checkValue(field, raw[field.Key])
		if err != nil {
			return nil, err
		}
		if !present {
			if field.Required {
				return nil, refuse(ErrAnswers, field.Key, "is required")
			}
			continue
		}
		values[field.Key] = value
	}
	return values, nil
}

// strictObject reads a JSON object, refusing a repeated key, which a plain
// decode would silently resolve to its last value.
func strictObject(data json.RawMessage) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, refuse(ErrAnswers, "", "the answers must be a JSON object")
	}
	out := map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, refuse(ErrAnswers, "", "the answers are not valid JSON")
		}
		key := token.(string)
		if _, repeated := out[key]; repeated {
			return nil, refuse(ErrAnswers, key, "is given twice")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, refuse(ErrAnswers, key, "is not valid JSON")
		}
		out[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, refuse(ErrAnswers, "", "the answers are not valid JSON")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, refuse(ErrAnswers, "", "the answers hold more than one JSON value")
	}
	return out, nil
}

var phoneShape = regexp.MustCompile(`^\+?[0-9 ().\-]+$`)

// checkValue reads one field's answer. present is false for an absent
// field, null, or an empty string.
func checkValue(field Field, raw json.RawMessage) (value string, present bool, err error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false, nil
	}
	if field.Kind == Checkbox {
		var checked bool
		if json.Unmarshal(raw, &checked) != nil {
			return "", false, refuse(ErrAnswers, field.Key, "must be true or false")
		}
		if field.Required && !checked {
			return "", false, refuse(ErrAnswers, field.Key, "must be checked")
		}
		return strconv.FormatBool(checked), true, nil
	}
	if field.Kind == Number {
		var number json.Number
		if raw[0] == '"' || json.Unmarshal(raw, &number) != nil {
			return "", false, refuse(ErrAnswers, field.Key, "must be a number")
		}
		v, err := strconv.ParseFloat(number.String(), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > MaxNumber {
			return "", false, refuse(ErrAnswers, field.Key, "must be a number within ±%g", MaxNumber)
		}
		if field.Min != nil && v < *field.Min || field.Max != nil && v > *field.Max {
			return "", false, refuse(ErrAnswers, field.Key, "is outside the range the form allows")
		}
		return strconv.FormatFloat(v, 'f', -1, 64), true, nil
	}
	var text string
	if raw[0] != '"' || json.Unmarshal(raw, &text) != nil {
		return "", false, refuse(ErrAnswers, field.Key, "must be text")
	}
	if field.Kind == Textarea {
		text = strings.TrimSpace(safetext.Clean(text))
	} else {
		text = safetext.CleanLine(text)
	}
	if text == "" {
		return "", false, nil
	}
	limit := map[Kind]int{Text: MaxText, Textarea: MaxTextarea, Email: MaxEmail, Phone: MaxPhone, URL: MaxURL, Date: 10, Select: parts.MaxOption, Radio: parts.MaxOption}[field.Kind]
	if n := safetext.Len(text); n > limit {
		return "", false, refuse(ErrAnswers, field.Key, "is %d characters, more than %d", n, limit)
	}
	switch field.Kind {
	case Email:
		address, err := mail.ParseAddress(text)
		at := strings.LastIndexByte(text, '@')
		if err != nil || address.Address != text || address.Name != "" || at < 1 || !strings.Contains(text[at+1:], ".") {
			return "", false, refuse(ErrAnswers, field.Key, "must be an email address")
		}
	case Phone:
		digits := 0
		for _, r := range text {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if !phoneShape.MatchString(text) || digits < 5 || digits > 20 {
			return "", false, refuse(ErrAnswers, field.Key, "must be a phone number")
		}
	case URL:
		href, ok := safetext.LinkPolicy{}.CheckLink(text)
		if !ok || !strings.HasPrefix(href, "https://") {
			return "", false, refuse(ErrAnswers, field.Key, "must be an https address")
		}
	case Date:
		at, err := time.Parse(parts.DateLayout, text)
		if err != nil {
			return "", false, refuse(ErrAnswers, field.Key, "must be a date as YYYY-MM-DD")
		}
		earliest, latest := EarliestDate, LatestDate
		if field.Earliest != "" {
			earliest, _ = time.Parse(parts.DateLayout, field.Earliest)
		}
		if field.Latest != "" {
			latest, _ = time.Parse(parts.DateLayout, field.Latest)
		}
		if at.Before(earliest) || at.After(latest) {
			return "", false, refuse(ErrAnswers, field.Key, "is outside the dates the form allows")
		}
	case Select, Radio:
		for _, option := range field.Options {
			if option == text {
				return text, true, nil
			}
		}
		return "", false, refuse(ErrAnswers, field.Key, "is not one of the form's options")
	}
	return text, true, nil
}
