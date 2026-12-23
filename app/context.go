// Package app provides HTTP request context and response utilities.
// The context system wraps HTTP requests and responses with framework-specific
// functionality including session management, validation, templating, and more.
package app

import (
	"context"
	"crypto/rand"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"lemmego.org/session"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	inertia "github.com/romsar/gonertia/v3"
	"lemmego.org/shared"

	"lemmego.org/req"

	"github.com/a-h/templ"
)

func init() {
	gob.Register(shared.ValidationErrors{})
	gob.Register(map[string][]string{})
}

// Context is the request a handler is serving and every way of answering
// it: func(c app.Context) error. It is a pointer to Ctx, one per request,
// built by the router.
//
// It is an alias rather than an interface: there is one implementation, so an
// interface bought nothing but a dynamic call per method. The small
// interfaces below — GetSetter, HttpProvider, HttpResponder and the rest —
// remain for code that wants to accept only part of a request, and *Ctx
// satisfies each of them.
type Context = *Ctx

// GetSetter provides key-value storage for request-scoped data.
// This allows storing and retrieving arbitrary data during request processing.
type GetSetter interface {
	// Get retrieves a value by key from the context storage
	Get(key string) any
	// Set stores a value by key in the context storage
	Set(key string, value any)
}

// RequestGetSetter provides access to the underlying HTTP request.
type RequestGetSetter interface {
	// Request returns the underlying *http.Request
	Request() *http.Request
	// SetRequest sets the underlying *http.Request
	SetRequest(r *http.Request)
}

type HeaderGetSetter interface {
	Header(key string) string
	SetHeader(key string, value string) HeaderGetSetter
}

type RequestResponseResolver interface {
	Request() *http.Request
	ResponseWriter() http.ResponseWriter
	RequestContext() context.Context
}

// RequestBodyValidator gives a request's validator, translated for it.
//
// It held Validate(body req.Validator) error until v0.6.0, when Validate on
// *Ctx became the generic Validate[T](), which no interface can declare.
type RequestBodyValidator interface {
	Validator() *Validator
}

// Translating is the request's access to messages in the reader's language.
//
// T returns nil when no translator is registered, which every caller in the
// framework treats as "fall back to the embedded English" rather than as an
// error — an application without i18n is a valid application.
type Translating interface {
	T() Translator
	Locale() string
}

type InputDecoder interface {
	ParseInput(inputStruct any) error
	// Deprecated: use c.Validate[T]() on the Context to bind and validate,
	// or ParseInput to bind alone; both return the error this discards.
	Input(inputStruct any) any
	DecodeJSON(v interface{}) error
}

type BodyParser interface {
	Body() (map[string][]string, error)
	Form() (map[string][]string, error)
	FormFile(key string) (multipart.File, *multipart.FileHeader, error)
	HasFile(key string) bool
	HasMultiPartRequest() bool
	HasFormDataRequest() bool
	HasFormURLEncodedRequest() bool
	HasJSONRequest() bool
}

type AcceptHeaderResolver interface {
	WantsJSON() bool
	WantsHTML() bool
	WantsXML() bool
}

type ParamQueryResolver interface {
	Param(key string) string
	Query(key string) string
}

type CookieGetSetter interface {
	Cookie(name string) *http.Cookie
	SetCookie(cookie *http.Cookie) CookieGetSetter
}

type SessionGetSetter interface {
	Session(key string) any
	// Deprecated: use c.SessionAs[string](key) on the Context.
	SessionString(key string) string
	PopSession(key string) any
	// Deprecated: use c.PopSessionAs[string](key) on the Context.
	PopSessionString(key string) string
	PutSession(key string, value any) SessionGetSetter
}

type ErrorProvider interface {
	Error(status int, err error) error
	ValidationError(err error) error
	InternalServerError(err ...error) error
	NotFound(err ...error) error
	BadRequest(err ...error) error
	Unauthorized(err ...error) error
	Forbidden(err ...error) error
	PageExpired(err ...error) error
	MethodNotAllowed(err ...error) error
	UnprocessableEntity(err ...error) error
	NoContent() error
}

type FileResponder interface {
	StorageFile(path string, headers ...map[string][]string) error
	File(path string, headers ...map[string][]string) error
	// StreamFile writes an already-opened file body to the response and closes it.
	// Supply Content-Type and any cache or security headers in headers.
	StreamFile(file io.ReadCloser, filename string, headers ...map[string][]string) error
}

type HttpResponder interface {
	io.Writer
	FileResponder
	ResponseRenderer
	// JSON writes body as JSON: a map, a struct, a slice — anything
	// encoding/json encodes — with the status set by SetStatus, or 200.
	JSON(body any) error
	XML(v any) error
	Text(body []byte) error
	HTML(body []byte) error
	// Templ renders an a-h/templ component. It sits with the other response
	// writers because that is what it is, so code that accepts an
	// HttpResponder can render one too.
	Templ(component templ.Component) error
	Redirect(url string) error
	Back() error
}

// Renderer defines the interface for types that can render content.
type Renderer interface {
	Render(w io.Writer) error
}

type ResponseRenderer interface {
	Render(r Renderer) error
}

type Downloader interface {
	Download(path string, filename string) error
}

type Uploader interface {
	// Upload stores a multipart file from a form field. When filename is omitted
	// or empty, the stored name is random and its suffix comes from the detected
	// content type. A supplied filename must be chosen by the server, never copied
	// from the client's multipart header.
	Upload(uploadedFileName string, dir string, filename ...string) (*os.File, error)
	// UploadOn is Upload against a named disk. Its optional filename follows the
	// same server-selected filename contract as Upload.
	//
	// It exists because "which disk" is a decision per upload, not per
	// application: an avatar belongs on a disk that is served over HTTP and a
	// signed contract belongs on one that is not, and a single default disk
	// forces both into the same directory. That is how a project ends up
	// serving its logs to reach its avatars.
	UploadOn(disk string, uploadedFileName string, dir string, filename ...string) (*os.File, error)
	// StoreUpload writes an already-opened upload to the configured disk.
	//
	// Upload works by form field name, which cannot serve a repeated field:
	// FormFile returns the first file and nothing can reach the others. An
	// input bound by httpin already holds every file it was sent, so this
	// takes the file rather than the name.
	StoreUpload(file multipart.File, dir string, filename string) (*os.File, error)
	// StoreUploadOn is StoreUpload against a named disk.
	StoreUploadOn(disk string, file multipart.File, dir string, filename string) (*os.File, error)
}

type HttpProvider interface {
	ParamQueryResolver
	InputDecoder
	BodyParser
	RequestBodyValidator
	Translating
	HeaderGetSetter
	AcceptHeaderResolver
	RequestGetSetter
	RequestResponseResolver
	CookieGetSetter
	SessionGetSetter
	HttpResponder
	Downloader
	Uploader
	ErrorProvider
	IsReading() bool
	Status() int
	SetStatus(code int) HttpResponder
	WriteStatus(code int) HttpResponder
	Referer() string
}

// Ctx is one request in flight. Handlers receive it as Context; nothing
// outside the router builds one except NewContext.
type Ctx struct {
	// mu guards the input store and the multipart form against concurrent
	// handlers on one request.
	mu      sync.Mutex
	app     App
	request *http.Request
	writer  http.ResponseWriter
	status  int

	multipartFormOwned bool
	multipartFormOnce  sync.Once

	handlers []Handler
	index    int
}

// NewContext wraps a raw request so code written against Context can run
// inside a plain http.Handler. It is also how a test builds a request to hand
// to a function taking a Context: there is nothing to implement.
//
// Almost nothing should need this: a handler registered through the router
// already receives a Context. It exists for the case where a package mounts a
// third-party http.Handler on the router — a management dashboard, an
// embedded admin UI — and needs to run a framework concern such as
// authentication in front of it. Without it, ctx is unexported and such a
// handler is cut off from auth, sessions and the container entirely.
//
// The returned Context has no handler chain, so Next is a no-op that returns
// nil. Note that Set rebinds the underlying request: pass c.Request() on to
// the wrapped handler, not the original, or values written by a middleware
// are lost.
//
// The request it holds carries a on its context (see ContextWithApp), as a
// request routed by the application does.
func NewContext(a App, w http.ResponseWriter, r *http.Request) Context {
	return &Ctx{app: a, request: requestWithApp(a, r), writer: w, index: -1}
}

func (c *Ctx) Write(p []byte) (n int, err error) {
	return c.writer.Write(p)
}

func (c *Ctx) WriteStatus(code int) HttpResponder {
	c.SetStatus(code)
	c.writer.WriteHeader(code)
	return c
}

// Next runs the next middleware or handler in the chain.
func (c *Ctx) Next() error {
	c.index++
	if c.index < len(c.handlers) {
		return c.handlers[c.index](c)
	}
	return nil
}

// SetCookie sets a cookie on the response writer
func (c *Ctx) SetCookie(cookie *http.Cookie) CookieGetSetter {
	http.SetCookie(c.writer, cookie)
	return c
}

func (c *Ctx) Cookie(name string) *http.Cookie {
	cookie, err := c.request.Cookie(name)
	if err != nil {
		return nil
	}

	return cookie
}

func (c *Ctx) Validator() *Validator {
	return NewValidator(WithTranslator(c.T()))
}

// T returns the request's translator.
//
// The per-request, locale-bound one when a translating middleware has set
// one; the container's otherwise; and nil when no provider is registered at
// all — which the validator reads as "use the embedded English", so an
// application without i18n behaves exactly as it did before there was any.
func (c *Ctx) T() Translator {
	if t, ok := c.Get(translatorKey).(Translator); ok && t != nil {
		return t
	}
	// Lookup rather than Get: an application with no translator is a valid
	// application, and Get panics on an unregistered service.
	//
	// And guarded on the application being there at all, because a context
	// can be built without one — res's own render tests do exactly that,
	// and found this by crashing.
	if a := c.App(); a != nil {
		if l, ok := Lookup[Localizer](a); ok && l != nil {
			return l
		}
	}
	return nil
}

// translateHTTP localises one of the standard HTTP messages.
//
// Keyed by status rather than by the sentinel, because the sentinels are
// shared singletons — see defaultHTTPMessage. Only the framework's own
// generic text is replaced: a handler that answered NotFound with "No such
// invoice" said something specific, and a generic "Not Found" would throw it
// away.
func (c *Ctx) translateHTTP(m HttpMessage) string {
	if m.Message != defaultHTTPMessage[m.Status] {
		return m.Message
	}
	key := "http." + strconv.Itoa(m.Status)
	if t := c.T(); t != nil && t.Has(key) {
		return t.Get(key)
	}
	if text, ok := builtinMessages[key]; ok {
		return text
	}
	return m.Message
}

// Locale returns the request's locale, or "" when nothing is translating.
func (c *Ctx) Locale() string {
	type locales interface{ Locale() string }
	if l, ok := c.T().(locales); ok {
		return l.Locale()
	}
	return ""
}

// Inputs returns a request-bound helper for parsing and validating typed input.
func (c *Ctx) Inputs() *InputBinder {
	return &InputBinder{context: c}
}

func (c *Ctx) ParseInput(inputStruct any) error {
	err := req.ParseInput(c, inputStruct)
	if err != nil {
		return err
	}

	return nil
}

// Input parses the request into inputStruct, a pointer, and returns it, or
// nil when the request could not be parsed.
//
// Deprecated: use Validate — `in, err := c.Validate[T]()` — which returns a
// T rather than an any to assert, validates it, and returns the decode error
// this discards. To bind without validating, use ParseInput(&in). Input will
// be removed in a later release.
func (c *Ctx) Input(inputStruct any) any {
	err := req.In(c, inputStruct)
	if err != nil {
		return nil
	}
	return c.Get(HTTPInKey)
}

func (c *Ctx) setInput(inputStruct any) error {
	err := req.In(c, inputStruct)
	if err != nil {
		return err
	}
	return nil
}

func (c *Ctx) getInput() any {
	return c.Get(HTTPInKey)
}

func (c *Ctx) Render(r Renderer) error {
	started := time.Now()
	writer := &renderStatusWriter{ResponseWriter: c.ResponseWriter(), status: c.status}
	err := r.Render(writer)
	// A renderer that wrote nothing still answers with the handler's status.
	if err == nil && !writer.wrote && c.status != 0 {
		writer.WriteHeader(c.status)
	}
	// Reported after the body is written, because a render's duration and
	// its error are what a view panel is for and neither is known before.
	renderObserved(c.RequestContext(), r, nil, c.status, time.Since(started), err)
	return err
}

// App returns the application serving the request.
func (c *Ctx) App() App {
	return c.app
}

// Config returns the configuration of the application serving the request,
// or the defaults for a Context built without an application. It is never
// nil.
func (c *Ctx) Config() *Config {
	if c.app != nil {
		if cfg := c.app.Config(); cfg != nil {
			return cfg
		}
	}
	cfg := DefaultConfig()
	return &cfg
}

// Services returns the service view for this request's application.
func (c *Ctx) Services() ServiceView {
	if c == nil || c.app == nil {
		return ServiceView{}
	}
	return c.app.Services()
}

func (c *Ctx) Request() *http.Request {
	return c.request
}

func (c *Ctx) ResponseWriter() http.ResponseWriter {
	return c.writer
}

func (c *Ctx) RequestContext() context.Context {
	return c.request.Context()
}

func (c *Ctx) Templ(component templ.Component) error {
	c.writer.Header().Set("content-type", "text/html")
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.writer.WriteHeader(c.status)
	started := time.Now()
	err := component.Render(c.Request().Context(), c.writer)
	// Observed here too, and not only in Render. This is a second view path
	// — it takes a component rather than a Renderer and never reaches
	// Render — so a view panel built on Render alone would be silently blind
	// to every page an application renders this way.
	renderObserved(c.RequestContext(), nil, component, c.status, time.Since(started), err)
	return err
}

func (c *Ctx) SetStatus(code int) HttpResponder {
	c.status = code
	return c
}

func (c *Ctx) Status() int {
	return c.status
}

func (c *Ctx) Header(key string) string {
	return c.request.Header.Get(key)
}

func (c *Ctx) SetHeader(key string, value string) HeaderGetSetter {
	c.writer.Header().Add(key, value)
	return c
}

func (c *Ctx) WantsJSON() bool {
	return req.WantsJSON(c.request)
}

func (c *Ctx) WantsHTML() bool {
	return req.WantsHTML(c.request)
}

func (c *Ctx) WantsXML() bool {
	return req.WantsXML(c.request)
}

func (c *Ctx) JSON(body any) error {
	response, err := json.Marshal(body)
	if err != nil {
		return err
	}
	c.writer.Header().Set("content-Type", "application/json")
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.writer.WriteHeader(c.status)
	_, err = c.writer.Write(response)
	return err
}

func (c *Ctx) XML(v any) error {
	var response []byte
	switch val := v.(type) {
	case []byte:
		response = val
	case string:
		response = []byte(val)
	case M, map[string]any:
		response = marshalMapToXML(val)
	default:
		var err error
		response, err = xml.Marshal(v)
		if err != nil {
			return err
		}
	}
	c.writer.Header().Set("content-Type", "application/xml")
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.writer.WriteHeader(c.status)
	_, err := c.writer.Write(response)
	return err
}

func marshalMapToXML(v any) []byte {
	var buf strings.Builder
	buf.WriteString("<response>")
	var mm map[string]any
	switch value := v.(type) {
	case M:
		mm = map[string]any(value)
	case map[string]any:
		mm = value
	}
	for k, val := range mm {
		name := xmlElementName(k)
		fmt.Fprintf(&buf, "<%s>%s</%s>", name, xmlEscape(fmt.Sprint(val)), name)
	}
	buf.WriteString("</response>")
	return []byte(buf.String())
}

func xmlElementName(s string) string {
	var buf strings.Builder
	for i, r := range s {
		valid := unicode.IsLetter(r) || r == '_'
		if i > 0 {
			valid = valid || unicode.IsDigit(r) || r == '-' || r == '.'
		}
		if valid {
			buf.WriteRune(r)
		} else {
			buf.WriteByte('_')
		}
	}
	if buf.Len() == 0 {
		return "_"
	}
	return buf.String()
}

func xmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}

func (c *Ctx) authUser(sessKey string) any {
	return c.PopSession(sessKey)
}

func (c *Ctx) Text(body []byte) error {
	c.writer.Header().Set("content-type", "text/plain")
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.writer.WriteHeader(c.status)
	_, err := c.writer.Write(body)
	return err
}

func (c *Ctx) HTML(body []byte) error {
	c.writer.Header().Set("content-type", "text/html")
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.writer.WriteHeader(c.status)
	_, err := c.writer.Write(body)
	return err
}

func (c *Ctx) Redirect(url string) error {
	c.writer.Header().Set("Location", url)
	if c.status == 0 {
		c.status = http.StatusFound
	}
	c.WriteStatus(c.status)
	return nil
}

func (c *Ctx) withInput() *Ctx {
	body, err := c.Form()
	if err == nil && body != nil {
		c.PutSession("input", body)
	}
	return c
}

func (c *Ctx) Back() error {
	target := c.Referer()
	if target == "" {
		// Without a Referer there is nothing to go "back" to, and redirecting
		// to an empty location is not a response any client can follow. The
		// current path re-renders the page the request came from.
		target = c.Request().URL.Path
		if target == "" {
			target = "/"
		}
	}
	return c.Redirect(target)
}

func (c *Ctx) Referer() string {
	return c.request.Referer()
}

func (c *Ctx) HasMultiPartRequest() bool {
	return req.HasMultiPart(c.request)
}

func (c *Ctx) HasFormDataRequest() bool {
	return req.HasFormData(c.request)
}

func (c *Ctx) HasFormURLEncodedRequest() bool {
	return req.HasFormUrlEncoded(c.request)
}

func (c *Ctx) HasJSONRequest() bool {
	return req.HasJSON(c.request)
}

func (c *Ctx) isInertiaRequest() bool {
	return inertia.IsInertiaRequest(c.request)
}

func (c *Ctx) IsReading() bool {
	return c.request.Method == "GET" || c.request.Method == "HEAD" || c.request.Method == "OPTIONS"
}

func (c *Ctx) Param(key string) string {
	return c.Request().PathValue(key)
}

func (c *Ctx) Query(key string) string {
	return c.request.URL.Query().Get(key)
}

func (c *Ctx) Form() (map[string][]string, error) {
	if c.request.Form != nil {
		return c.request.Form, nil
	}

	if c.HasMultiPartRequest() {
		if err := c.parseMultipartForm(); err != nil {
			return nil, err
		}
	}

	if c.HasFormURLEncodedRequest() {
		if err := c.request.ParseForm(); err != nil {
			return nil, err
		}
	}
	return c.request.Form, nil
}

func (c *Ctx) Body() (map[string][]string, error) {
	if c.request.Form != nil {
		return c.request.Form, nil
	}

	if err := c.request.ParseForm(); err != nil {
		return nil, err
	}
	return c.request.Form, nil
}

func (c *Ctx) FormFile(key string) (multipart.File, *multipart.FileHeader, error) {
	if err := c.parseMultipartForm(); err != nil {
		return nil, nil, err
	}

	file, header, err := c.request.FormFile(key)
	if err != nil {
		c.cleanupMultipartForm()
		return nil, nil, err
	}
	if !c.multipartFormOwned {
		return file, header, nil
	}
	return &multipartFile{File: file, cleanup: c.cleanupMultipartForm}, header, nil
}

func (c *Ctx) HasFile(key string) bool {
	if err := c.parseMultipartForm(); err != nil {
		return false
	}
	return c.request.MultipartForm != nil && len(c.request.MultipartForm.File[key]) > 0
}

func (c *Ctx) parseMultipartForm() error {
	if c.request.MultipartForm != nil {
		return nil
	}
	if err := c.request.ParseMultipartForm(32 << 20); err != nil {
		return err
	}
	c.multipartFormOwned = true
	return nil
}

func (c *Ctx) cleanupMultipartForm() {
	if !c.multipartFormOwned || c.request.MultipartForm == nil {
		return
	}
	c.multipartFormOnce.Do(func() {
		if err := c.request.MultipartForm.RemoveAll(); err != nil {
			slog.Info("Multipart form files could not be removed", "Error:", err)
		}
	})
}

type multipartFile struct {
	multipart.File
	cleanup func()
	once    sync.Once
	err     error
}

func (f *multipartFile) Close() error {
	f.once.Do(func() {
		f.err = f.File.Close()
		f.cleanup()
	})
	return f.err
}

func (c *Ctx) Upload(uploadedFileName string, dir string, filename ...string) (*os.File, error) {
	return c.UploadOn("", uploadedFileName, dir, filename...)
}

func (c *Ctx) UploadOn(disk string, uploadedFileName string, dir string, filename ...string) (*os.File, error) {
	file, header, err := c.FormFile(uploadedFileName)
	if err == nil {
		defer func() {
			if err := file.Close(); err != nil {
				slog.Info("Form file could not be closed", "Error:", err)
			}
		}()

		if len(filename) > 0 && filename[0] != "" {
			header.Filename = filename[0]
		} else {
			header.Filename, err = generatedUploadFilename(header)
			if err != nil {
				return nil, err
			}
		}

		fss, err := c.disk(disk)
		if err != nil {
			return nil, err
		}

		return fss.Upload(file, header, dir)
	}

	if err != nil && !errors.Is(err, http.ErrMissingFile) {
		return nil, fmt.Errorf("could not get form file: %w", err)
	}
	return nil, errors.New("file with the provided uploadedFileName does not exist")
}

// generatedUploadFilename keeps client-controlled names out of storage paths.
// The random basename also avoids collisions between uploads with the same
// original name; the suffix, when one is known, comes from sniffed content.
func generatedUploadFilename(header *multipart.FileHeader) (string, error) {
	contentType, err := sniffUpload(header)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("could not identify uploaded file type: %w", err)
	}

	extension := ""
	if err == nil {
		extensions, _ := mime.ExtensionsByType(mediaType(contentType))
		sort.Strings(extensions)
		for _, candidate := range extensions {
			if len(candidate) < 2 || len(candidate) > 16 || candidate[0] != '.' {
				continue
			}
			safe := true
			for _, r := range candidate[1:] {
				if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
					safe = false
					break
				}
			}
			if safe {
				extension = candidate
				break
			}
		}
	}

	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("could not generate uploaded file name: %w", err)
	}
	return hex.EncodeToString(random) + extension, nil
}

// StoreUpload writes an already-opened upload to the configured disk.
//
// The filename is the caller's, never the client's: a client-supplied name
// brings a path traversal, a collision between two people's "screenshot.png",
// and a cache that cannot be busted. It is required rather than optional for
// that reason — there is no sensible default that is also safe.
func (c *Ctx) StoreUpload(file multipart.File, dir string, filename string) (*os.File, error) {
	return c.StoreUploadOn("", file, dir, filename)
}

func (c *Ctx) StoreUploadOn(disk string, file multipart.File, dir string, filename string) (*os.File, error) {
	if file == nil {
		return nil, errors.New("StoreUpload: no file")
	}
	if filename == "" {
		return nil, errors.New("StoreUpload: a filename is required")
	}

	fss, err := c.disk(disk)
	if err != nil {
		return nil, err
	}

	return fss.Upload(file, &multipart.FileHeader{Filename: filename}, dir)
}

// disk resolves a disk by name, or the default when the name is empty.
func (c *Ctx) disk(name string) (Disk, error) {
	fm := c.App().FileSystem()
	if fm == nil {
		e := errors.New("FileManager not set")
		slog.Error(e.Error())
		return nil, e
	}
	if name == "" {
		return fm.Disk()
	}
	return fm.Disk(name)
}

func (c *Ctx) File(path string, headers ...map[string][]string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return c.Error(http.StatusNotFound, fmt.Errorf("file not found: %s", path))
	}

	file, err := os.Open(path)
	if err != nil {
		return c.Error(http.StatusInternalServerError, fmt.Errorf("could not open file: %w", err))
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Info("File could not be closed", "Error:", err)
		}
	}()

	c.writer.Header().Set("content-type", mime.TypeByExtension(filepath.Ext(file.Name())))
	c.writer.Header().Set("content-disposition", fmt.Sprintf("inline; filename=%s", filepath.Base(path)))

	if len(headers) > 0 {
		for key, values := range headers[0] {
			for _, value := range values {
				c.writer.Header().Set(key, value)
			}
		}
	}
	_, err = io.Copy(c.writer, file)
	return err
}

func (c *Ctx) StreamFile(file io.ReadCloser, filename string, headers ...map[string][]string) error {
	if file == nil {
		return errors.New("StreamFile: no file")
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Info("File stream could not be closed", "Error:", err)
		}
	}()

	if disposition := mime.FormatMediaType("inline", map[string]string{"filename": filename}); disposition != "" {
		c.writer.Header().Set("content-disposition", disposition)
	}
	if len(headers) > 0 {
		for key, values := range headers[0] {
			for _, value := range values {
				c.writer.Header().Set(key, value)
			}
		}
	}
	_, err := io.Copy(c.writer, file)
	return err
}

func (c *Ctx) StorageFile(path string, headers ...map[string][]string) error {
	fm := c.App().FileSystem()
	//fm := fs.Get(c.App())
	if fm == nil {
		e := errors.New("FileManager not set")
		slog.Error(e.Error())
		return e
	}

	fss, err := fm.Disk()

	if err != nil {
		return err
	}
	if exists, err := fss.Exists(path); err != nil || !exists {
		return c.Error(http.StatusNotFound, fmt.Errorf("file not found: %s", path))
	}

	file, err := fss.Open(path)
	if err != nil {
		return c.Error(http.StatusInternalServerError, fmt.Errorf("could not open file: %w", err))
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Info("File could not be closed", "Error:", err)
		}
	}()

	c.writer.Header().Set("content-type", mime.TypeByExtension(filepath.Ext(file.Name())))
	c.writer.Header().Set("content-disposition", fmt.Sprintf("inline; filename=%s", filepath.Base(path)))

	if len(headers) > 0 {
		for key, values := range headers[0] {
			for _, value := range values {
				c.writer.Header().Set(key, value)
			}
		}
	}

	_, err = io.Copy(c.writer, file)
	return err
}

func (c *Ctx) Download(path string, filename string) error {
	fm := c.App().FileSystem()
	//fm := fs.Get(c.App())
	if fm == nil {
		e := errors.New("FileManager not set")
		slog.Error(e.Error())
		return e
	}

	fss, err := fm.Disk()
	if err != nil {
		return err
	}

	if exists, err := fss.Exists(path); err != nil || !exists {
		return c.Error(http.StatusNotFound, fmt.Errorf("file not found: %s", path))
	}

	file, err := fss.Open(path)
	if err != nil {
		return c.Error(http.StatusInternalServerError, fmt.Errorf("could not open file: %w", err))
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Info("File could not be closed", "Error:", err)
		}
	}()

	c.writer.Header().Set("content-type", "application/octet-stream")
	c.writer.Header().Set("content-disposition", fmt.Sprintf("attachment; filename=%s", filename))
	_, err = io.Copy(c.writer, file)
	return err
}

func (c *Ctx) SetRequest(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.request = r
}

func (c *Ctx) Set(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.request = c.request.WithContext(context.WithValue(c.request.Context(), key, value))
}

func (c *Ctx) Get(key string) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.request.Context().Value(key)
}

func (c *Ctx) PutSession(key string, value any) SessionGetSetter {
	sess, ok := Lookup[*session.Session](c.App())
	if !ok || sess == nil {
		e := errors.New("session not set")
		slog.Error(e.Error())
		return nil
	}

	sess.Put(c.Request().Context(), key, value)
	return c
}

func (c *Ctx) PopSession(key string) any {
	sess, ok := Lookup[*session.Session](c.App())
	if !ok || sess == nil {
		e := errors.New("session not set")
		slog.Error(e.Error())
		return nil
	}

	return sess.Pop(c.Request().Context(), key)
}

// PopSessionString removes the session value under key and returns it when
// it is a string, or "".
//
// Deprecated: use PopSessionAs[string], which also says whether there was
// one. PopSessionString will be removed in a later release.
func (c *Ctx) PopSessionString(key string) string {
	sess, ok := Lookup[*session.Session](c.App())
	if !ok || sess == nil {
		e := errors.New("session not set")
		slog.Error(e.Error())
		return ""
	}

	return sess.PopString(c.Request().Context(), key)
}

func (c *Ctx) Session(key string) any {
	sess, ok := Lookup[*session.Session](c.App())
	if !ok || sess == nil {
		e := errors.New("session not set")
		slog.Error(e.Error())
		return nil
	}

	return sess.Get(c.Request().Context(), key)
}

// SessionString returns the session value under key when it is a string, or
// "".
//
// Deprecated: use SessionAs[string], which also says whether there was one.
// SessionString will be removed in a later release.
func (c *Ctx) SessionString(key string) string {
	sess, ok := Lookup[*session.Session](c.App())
	if !ok || sess == nil {
		e := errors.New("session not set")
		slog.Error(e.Error())
		return ""
	}

	return sess.GetString(c.Request().Context(), key)
}

func (c *Ctx) Error(status int, err error) error {
	if c.WantsJSON() {
		return c.SetStatus(status).JSON(M{"message": err.Error()})
	}
	// Set rather than left to net/http, which sniffs it on the wire where
	// middleware reading the header, observe's among them, never sees it.
	if c.writer.Header().Get("Content-Type") == "" {
		c.writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	c.writer.WriteHeader(status)
	if _, e := c.writer.Write([]byte(err.Error())); e != nil {
		return err
	}
	return nil
}

func (c *Ctx) ValidationError(err error) error {
	var e shared.ValidationErrors

	if !errors.As(err, &e) {
		return c.Error(http.StatusInternalServerError, err)
	}

	// An Inertia request must receive an Inertia-shaped response. Deciding by
	// Accept or Referer gets this wrong: an XHR sends Accept: */*, which reads
	// as "wants JSON", so a failed form came back as a JSON body and the
	// client threw "All Inertia requests must receive a valid Inertia
	// response". The X-Inertia header is the reliable signal.
	if c.isInertia() {
		c.PutSession("errors", e)
		return c.withInput().Back()
	}

	if c.WantsJSON() || c.Referer() == "" {
		return c.SetStatus(http.StatusUnprocessableEntity).JSON(M{"errors": err})
	}

	c.PutSession("errors", e)

	return c.withInput().Back()
}

// IsInertia reports whether the request came from an Inertia client.
func (c *Ctx) isInertia() bool {
	return c.Header("X-Inertia") != ""
}

func (c *Ctx) InternalServerError(err ...error) error {
	if len(err) > 0 {
		return &InternalServerError{HttpMessage{http.StatusInternalServerError, fmt.Sprintf("server error: %s", err[0].Error())}}
	}
	return ErrInternalServerError
}

func (c *Ctx) NotFound(err ...error) error {
	if len(err) > 0 {
		return &NotFoundError{HttpMessage{http.StatusNotFound, fmt.Sprintf("not found: %s", err[0].Error())}}
	}
	return ErrNotFound
}

func (c *Ctx) BadRequest(err ...error) error {
	if len(err) > 0 {
		return &BadRequestError{HttpMessage{http.StatusBadRequest, fmt.Sprintf("bad request: %s", err[0].Error())}}
	}
	return ErrBadRequest
}

func (c *Ctx) Unauthorized(err ...error) error {
	if len(err) > 0 {
		return &UnauthorizedError{HttpMessage{http.StatusUnauthorized, fmt.Sprintf("unauthorized: %s", err[0].Error())}}
	}
	return ErrUnauthorized
}

func (c *Ctx) Forbidden(err ...error) error {
	if len(err) > 0 {
		return &ForbiddenError{HttpMessage{http.StatusForbidden, fmt.Sprintf("forbidden: %s", err[0].Error())}}
	}
	return ErrForbidden
}

func (c *Ctx) PageExpired(err ...error) error {
	if len(err) > 0 {
		return &PageExpiredError{HttpMessage{419, fmt.Sprintf("page expired: %s", err[0].Error())}}
	}
	return ErrPageExpired
}

func (c *Ctx) NoContent() error {
	c.SetStatus(http.StatusNoContent)
	c.writer.WriteHeader(http.StatusNoContent)
	return nil
}

func (c *Ctx) MethodNotAllowed(err ...error) error {
	if len(err) > 0 {
		return &MethodNotAllowedError{HttpMessage{http.StatusMethodNotAllowed, fmt.Sprintf("method not allowed: %s", err[0].Error())}}
	}
	return ErrMethodNotAllowed
}

func (c *Ctx) UnprocessableEntity(err ...error) error {
	if len(err) > 0 {
		return &UnprocessableEntityError{HttpMessage{http.StatusUnprocessableEntity, fmt.Sprintf("unprocessable entity: %s", err[0].Error())}}
	}
	return ErrUnprocessableEntity
}

func (c *Ctx) DecodeJSON(v any) error {
	return req.DecodeJSONBody(c.writer, c.request, v)
}

// renderStatusWriter holds a handler's status until the renderer first
// writes, and then sends it in place of whatever status the renderer chose.
//
// Writing the status before rendering sent the headers with it, so a
// renderer that sets its own — Inertia's Content-Type, Vary and X-Inertia —
// set them too late: a page given a 402 or a 404 lost them, and an Inertia
// visit to it was answered with a document the client could not read.
type renderStatusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *renderStatusWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if w.status != 0 {
		code = w.status
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *renderStatusWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the connection underneath.
func (w *renderStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// *Ctx is every one of the smaller interfaces a caller may accept in place of
// a whole request.
var (
	_ GetSetter               = (*Ctx)(nil)
	_ HttpProvider            = (*Ctx)(nil)
	_ HttpResponder           = (*Ctx)(nil)
	_ ErrorProvider           = (*Ctx)(nil)
	_ SessionGetSetter        = (*Ctx)(nil)
	_ CookieGetSetter         = (*Ctx)(nil)
	_ RequestResponseResolver = (*Ctx)(nil)
	_ Translating             = (*Ctx)(nil)
)
