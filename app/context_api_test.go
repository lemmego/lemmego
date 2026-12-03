package app

import (
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemmego/api/shared"
)

func TestContextRequestResponseAndContentHelpers(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/items/42?q=go", strings.NewReader("name=Ada"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html, application/xml;q=0.8")
	r.Header.Set("X-Probe", "request")
	r.AddCookie(&http.Cookie{Name: "sid", Value: "abc"})
	r.AddCookie(&http.Cookie{Name: "_token", Value: "csrf"})
	r.Header.Set("Referer", "/previous")
	r.SetPathValue("id", "42")
	w := httptest.NewRecorder()
	c := NewContext(nil, w, r)

	if c.App() != nil {
		t.Fatal("context without an app should have no app or services")
	}
	if _, ok := c.Services().Lookup[string](); ok {
		t.Fatal("context without an app should have an empty service view")
	}
	if err := c.Next(); err != nil {
		t.Fatalf("Next without a chain: %v", err)
	}
	if n, err := c.Write([]byte("written")); err != nil || n != 7 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if got := c.Request(); got != r || c.ResponseWriter() != w || c.RequestContext() != r.Context() {
		t.Fatal("request/response accessors returned the wrong objects")
	}
	if c.Param("id") != "42" || c.Query("q") != "go" || c.Referer() != "/previous" {
		t.Fatalf("param/query/referer = %q/%q/%q", c.Param("id"), c.Query("q"), c.Referer())
	}
	if c.IsReading() || !c.HasFormURLEncodedRequest() || c.HasJSONRequest() || c.HasMultiPartRequest() || c.HasFormDataRequest() {
		t.Fatal("request method/body-shape helpers reported an incorrect form request")
	}
	if !c.WantsHTML() || !c.WantsXML() || c.WantsJSON() {
		t.Fatal("Accept helpers reported incorrect media types")
	}
	if c.Header("X-Probe") != "request" || c.Cookie("sid").Value != "abc" || c.Cookie("missing") != nil {
		t.Fatal("request header/cookie helpers returned incorrect values")
	}
	c.SetHeader("X-Response", "one").SetHeader("X-Response", "two")
	if got := w.Header().Values("X-Response"); len(got) != 2 {
		t.Fatalf("response header values = %v", got)
	}
	if got, err := c.Form(); err != nil || len(got["name"]) != 1 || got["name"][0] != "Ada" {
		t.Fatalf("Form = %v, %v", got, err)
	}
	if got, err := c.Body(); err != nil || len(got["name"]) != 1 || got["name"][0] != "Ada" {
		t.Fatalf("Body = %v, %v", got, err)
	}
	if c.T() != nil || c.Locale() != "" || c.Validator() == nil {
		t.Fatal("context without a translator should use its default validator")
	}
	c.Set("key", "value")
	if c.Get("key") != "value" {
		t.Fatal("context key/value access failed")
	}
	c.Set(HTTPInKey, "parsed")
	if c.(*ctx).GetInput() != "parsed" {
		t.Fatal("GetInput did not return the saved input")
	}
	if c.(*ctx).IsInertiaRequest() {
		t.Fatal("non-Inertia form was classified as Inertia")
	}
	c.SetRequest(httptest.NewRequest(http.MethodGet, "/new", nil))
	if c.Request().URL.Path != "/new" || !c.IsReading() {
		t.Fatal("SetRequest did not replace the request")
	}
	if c.(*ctx).AuthUser("user") != nil {
		t.Fatal("AuthUser without a session should return nil")
	}
}

func TestContextInputValidationAndJSONDecoding(t *testing.T) {
	type input struct {
		Name string `form:"name"`
	}
	newFormContext := func() *ctx {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("name=Ada"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return NewContext(nil, httptest.NewRecorder(), r).(*ctx)
	}

	c := newFormContext()
	var parsed input
	if err := c.ParseInput(&parsed); err != nil || parsed.Name != "Ada" {
		t.Fatalf("ParseInput = %+v, %v", parsed, err)
	}
	c = newFormContext()
	var set input
	if err := c.SetInput(&set); err != nil || set.Name != "Ada" {
		t.Fatalf("SetInput = %+v, %v", set, err)
	}
	if got, ok := c.GetInput().(*input); !ok || got.Name != "Ada" {
		t.Fatalf("GetInput after SetInput = %#v", c.GetInput())
	}

	c = newFormContext()
	var validated validatableContextInput
	if err := c.Validate(&validated); err != nil || validated.Name != "Ada" {
		t.Fatalf("Validate = %+v, %v", validated, err)
	}
	if err := c.Validate(validatableContextInput{}); err == nil {
		t.Fatal("Validate accepted a non-pointer")
	}
	invalid := &validatableContextInput{validationErr: errors.New("invalid")}
	if err := newFormContext().Validate(invalid); err == nil || err.Error() != "invalid" {
		t.Fatalf("Validate error = %v, want validation error", err)
	}

	c = newFormContext()
	if got := c.Input(&input{}); got == nil {
		t.Fatal("Input did not return the parsed input")
	}
	badJSON := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"))
	badJSON.Header.Set("Content-Type", "application/json")
	c = NewContext(nil, httptest.NewRecorder(), badJSON).(*ctx)
	if got := c.Input(&input{}); got != nil {
		t.Fatalf("Input on malformed body = %v, want nil", got)
	}

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"Ada"}`))
	r.Header.Set("Content-Type", "application/json")
	c = NewContext(nil, httptest.NewRecorder(), r).(*ctx)
	var decoded map[string]string
	if err := c.DecodeJSON(&decoded); err != nil || decoded["name"] != "Ada" {
		t.Fatalf("DecodeJSON = %v, %v", decoded, err)
	}
}

type validatableContextInput struct {
	Name          string `form:"name"`
	validationErr error
}

func (v validatableContextInput) Validate() error { return v.validationErr }

type contextUploadFile struct{ strings.Reader }

func (contextUploadFile) Close() error { return nil }
func (contextUploadFile) Seek(offset int64, whence int) (int64, error) {
	return 0, nil
}

var _ multipart.File = (*contextUploadFile)(nil)

func TestContextMultipartAndStorageErrorPaths(t *testing.T) {
	r := multipartRequest(t, "photo.txt", []byte("photo"))
	c := NewContext(nil, httptest.NewRecorder(), r).(*ctx)
	if !c.HasMultiPartRequest() || !c.HasFormDataRequest() || c.HasFormURLEncodedRequest() || !c.HasFile("file") {
		t.Fatal("multipart/form-data helpers returned an incorrect result")
	}
	if c.IsInertiaRequest() {
		t.Fatal("request without X-Inertia header was classified as Inertia")
	}
	r.Header.Set("X-Inertia", "true")
	if !c.IsInertiaRequest() {
		t.Fatal("X-Inertia request header was not detected")
	}

	c = NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil)).(*ctx)
	if _, err := c.StoreUpload(nil, "uploads", "file.txt"); err == nil {
		t.Fatal("StoreUpload accepted a nil file")
	}
	if _, err := c.StoreUpload(&contextUploadFile{*strings.NewReader("body")}, "uploads", ""); err == nil {
		t.Fatal("StoreUpload accepted an empty filename")
	}
	appWithoutFS := Configure()
	c = NewContext(appWithoutFS, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)).(*ctx)
	if _, err := c.StoreUploadOn("", &contextUploadFile{*strings.NewReader("body")}, "uploads", "file.txt"); err == nil {
		t.Fatal("StoreUploadOn succeeded without a filesystem")
	}
	if err := c.StorageFile("missing", nil); err == nil {
		t.Fatal("StorageFile succeeded without a filesystem")
	}
	if err := c.Download("missing", "download.txt"); err == nil {
		t.Fatal("Download succeeded without a filesystem")
	}
}

func TestContextFileServesAndReportsMissingPaths(t *testing.T) {
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c := NewContext(nil, w, httptest.NewRequest(http.MethodGet, "/", nil)).(*ctx)
	if err := c.File(file, map[string][]string{"X-Test": {"header"}}); err != nil {
		t.Fatal(err)
	}
	if w.Body.String() != "contents" || w.Header().Get("X-Test") != "header" || !strings.Contains(w.Header().Get("Content-Disposition"), "note.txt") {
		t.Fatalf("File response = %q, headers %v", w.Body.String(), w.Header())
	}
	w = httptest.NewRecorder()
	c = NewContext(nil, w, httptest.NewRequest(http.MethodGet, "/", nil)).(*ctx)
	if err := c.File(filepath.Join(t.TempDir(), "missing")); err != nil || w.Code != http.StatusNotFound {
		t.Fatalf("missing File = %d, %v", w.Code, err)
	}
}

func TestWithInputKeepsTheRequestUsableWithoutASession(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("name=Ada"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := NewContext(nil, httptest.NewRecorder(), r).(*ctx)
	if c.WithInput() != c {
		t.Fatal("WithInput should return its context")
	}
}

func TestContextResponsesAndErrorHelpers(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/here", nil)
	w := httptest.NewRecorder()
	c := NewContext(nil, w, r).(*ctx)
	if err := c.Text([]byte("text")); err != nil || w.Body.String() != "text" || c.Status() != http.StatusOK {
		t.Fatalf("Text response = %d %q %v", w.Code, w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	c = NewContext(nil, w, r).(*ctx)
	c.SetCookie(&http.Cookie{Name: "out", Value: "cookie"})
	if !strings.Contains(w.Header().Get("Set-Cookie"), "out=cookie") {
		t.Fatalf("SetCookie header = %q", w.Header().Get("Set-Cookie"))
	}
	c.SetStatus(http.StatusAccepted)
	if err := c.Redirect("/next"); err != nil || w.Code != http.StatusAccepted || w.Header().Get("Location") != "/next" {
		t.Fatalf("Redirect = %d %q %v", w.Code, w.Header().Get("Location"), err)
	}

	w = httptest.NewRecorder()
	c = NewContext(nil, w, httptest.NewRequest(http.MethodGet, "/back", nil)).(*ctx)
	if err := c.Back(); err != nil || w.Header().Get("Location") != "/back" {
		t.Fatalf("Back fallback = %q, %v", w.Header().Get("Location"), err)
	}
	if err := NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)).(*ctx).NoContent(); err != nil {
		t.Fatalf("NoContent: %v", err)
	}

	for _, got := range []error{
		c.InternalServerError(), c.InternalServerError(errors.New("x")),
		c.NotFound(), c.NotFound(errors.New("x")), c.BadRequest(), c.BadRequest(errors.New("x")),
		c.Unauthorized(), c.Unauthorized(errors.New("x")), c.Forbidden(), c.Forbidden(errors.New("x")),
		c.PageExpired(), c.PageExpired(errors.New("x")), c.MethodNotAllowed(), c.MethodNotAllowed(errors.New("x")),
		c.UnprocessableEntity(), c.UnprocessableEntity(errors.New("x")),
	} {
		if got == nil {
			t.Fatal("error helper returned nil")
		}
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Accept", "application/json")
	c = NewContext(nil, w, r).(*ctx)
	if err := c.ValidationError(errors.New("bad")); err != nil || w.Code != http.StatusInternalServerError {
		t.Fatalf("non-validation ValidationError = %d %v", w.Code, err)
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Accept", "application/json")
	c = NewContext(nil, w, r).(*ctx)
	if err := c.ValidationError(shared.ValidationErrors{"name": {"required"}}); err != nil || w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("validation response = %d %v", w.Code, err)
	}
}
