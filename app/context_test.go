package app

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type uploadRecordingDisk struct {
	Disk
	filename string
}

func (d *uploadRecordingDisk) Upload(_ multipart.File, header *multipart.FileHeader, _ string) (*os.File, error) {
	d.filename = header.Filename
	return os.CreateTemp("", "upload-test-*")
}

type uploadTestFileSystem struct{ disk Disk }

func (f uploadTestFileSystem) Disk(...string) (Disk, error) { return f.disk, nil }

func multipartRequest(t *testing.T, filename string, contents []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return request
}

func TestFormFileClosesAndCleansOwnedMultipartFileOnce(t *testing.T) {
	request := multipartRequest(t, "large.txt", bytes.Repeat([]byte("x"), 32<<20+1))
	ctx := &Ctx{request: request}

	file, _, err := ctx.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	osFile, ok := file.(*multipartFile)
	if !ok {
		t.Fatalf("expected framework multipart file, got %T", file)
	}
	underlying, ok := osFile.File.(*os.File)
	if !ok {
		t.Fatalf("expected temporary os.File, got %T", osFile.File)
	}
	name := underlying.Name()

	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("expected multipart temp file to be removed, stat error: %v", err)
	}
}

func TestUploadWithoutFilenameUsesSafeNameDerivedFromContent(t *testing.T) {
	const clientFilename = "payload.php"
	request := multipartRequest(t, clientFilename, []byte("\x89PNG\r\n\x1a\ncontent"))
	a := Configure()
	disk := &uploadRecordingDisk{}
	registerTestService[FileSystem](t, a, uploadTestFileSystem{disk: disk})
	c := NewContext(a, httptest.NewRecorder(), request)

	storedFile, err := c.Upload("file", "avatars")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = storedFile.Close()
		_ = os.Remove(storedFile.Name())
	})

	if disk.filename == clientFilename {
		t.Fatalf("Upload used client filename %q as the stored filename", disk.filename)
	}
	if filepath.Base(disk.filename) != disk.filename {
		t.Fatalf("stored filename %q contains a path component", disk.filename)
	}
	if got := filepath.Ext(disk.filename); got != ".png" {
		t.Fatalf("stored filename %q has extension %q, want extension derived from PNG content", disk.filename, got)
	}
}

func TestUploadWithoutFilenameAllowsEmptyContentWithSafeName(t *testing.T) {
	const clientFilename = "empty.txt"
	request := multipartRequest(t, clientFilename, nil)
	a := Configure()
	disk := &uploadRecordingDisk{}
	registerTestService[FileSystem](t, a, uploadTestFileSystem{disk: disk})
	c := NewContext(a, httptest.NewRecorder(), request)

	storedFile, err := c.Upload("file", "avatars")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = storedFile.Close()
		_ = os.Remove(storedFile.Name())
	})

	if disk.filename == "" || disk.filename == clientFilename {
		t.Fatalf("empty upload stored filename = %q, want a non-empty server-generated name", disk.filename)
	}
}

func TestHasFileDoesNotOpenAnAlreadyParsedFile(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", nil)
	request.MultipartForm = &multipart.Form{File: map[string][]*multipart.FileHeader{
		"file": {{Filename: "file.txt"}},
	}}
	ctx := &Ctx{request: request}

	if !ctx.HasFile("file") {
		t.Fatal("expected HasFile to find the parsed file header")
	}
}

func TestXMLBytes(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML([]byte(`<status>ok</status>`))
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	ct := w.Header().Get("Content-Type")

	if ct != "application/xml" {
		t.Errorf("expected application/xml, got %s", ct)
	}
	if !strings.Contains(body, "<status>ok</status>") {
		t.Errorf("expected <status>ok</status>, got %s", body)
	}
}

func TestXMLString(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML("<root><item>hello</item></root>")
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	if !strings.Contains(body, "<item>hello</item>") {
		t.Errorf("expected <item>hello</item>, got %s", body)
	}
}

func TestXMLMap(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML(M{"status": "ok", "count": 42})
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	if !strings.Contains(body, "<response>") {
		t.Errorf("expected <response> root element, got %s", body)
	}
	if !strings.Contains(body, "<status>ok</status>") {
		t.Errorf("expected <status>ok</status>, got %s", body)
	}
	if !strings.Contains(body, "<count>42</count>") {
		t.Errorf("expected <count>42</count>, got %s", body)
	}
}

func TestXMLCustomStruct(t *testing.T) {
	type Result struct {
		Message string `xml:"message"`
		Code    int    `xml:"code"`
	}

	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML(Result{Message: "hello", Code: 200})
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	if !strings.Contains(body, "<message>hello</message>") {
		t.Errorf("expected <message>hello</message>, got %s", body)
	}
	if !strings.Contains(body, "<code>200</code>") {
		t.Errorf("expected <code>200</code>, got %s", body)
	}
}

func TestXMLStatus(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w, status: 201}

	err := c.XML(M{"created": true})
	if err != nil {
		t.Fatal(err)
	}

	if w.Code != 201 {
		t.Errorf("expected status 201, got %d", w.Code)
	}
}

func TestXMLEmptyMap(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML(M{})
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	if body != "<response></response>" {
		t.Errorf("expected <response></response>, got %s", body)
	}
}

func TestXMLSpecialChars(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.XML(M{"msg": "a < b & c > d"})
	if err != nil {
		t.Fatal(err)
	}

	body := w.Body.String()
	if !strings.Contains(body, "&lt;") || !strings.Contains(body, "&amp;") || !strings.Contains(body, "&gt;") {
		t.Errorf("expected escaped XML entities, got: %s", body)
	}
	if strings.Contains(body, "<msg>a < b") {
		t.Errorf("expected < to be escaped, got: %s", body)
	}
}

func TestXMLPlainMap(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	if err := c.XML(map[string]any{"status": "ok"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Body.String(), "<status>ok</status>") {
		t.Fatalf("expected plain map to be encoded, got %s", w.Body.String())
	}
}

func TestXMLMapSanitizesElementNames(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	if err := c.XML(map[string]any{"bad><name": "value"}); err != nil {
		t.Fatal(err)
	}
	if got := w.Body.String(); got != "<response><bad__name>value</bad__name></response>" {
		t.Fatalf("expected safe XML element name, got %s", got)
	}
}

func TestJSON(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.JSON(M{"key": "value", "num": 42})
	if err != nil {
		t.Fatal(err)
	}

	ct := w.Header().Get("Content-Type")
	if ct != "application/json" {
		t.Errorf("expected application/json, got %s", ct)
	}
	body := w.Body.String()
	if !strings.Contains(body, `"key"`) || !strings.Contains(body, `"value"`) {
		t.Errorf("expected JSON body, got %s", body)
	}
}

func TestJSONPreservesStatus(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w, status: 201}

	err := c.JSON(M{"created": true})
	if err != nil {
		t.Fatal(err)
	}

	if w.Code != 201 {
		t.Errorf("expected 201, got %d", w.Code)
	}
}

func TestJSONReturnsMarshalErrorWithoutWriting(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.JSON(M{"unsupported": func() {}})
	if err == nil {
		t.Fatal("expected JSON marshal error")
	}
	if w.Body.Len() != 0 {
		t.Fatalf("expected no response body, got %s", w.Body.String())
	}
	if w.Header().Get("Content-Type") != "" {
		t.Fatal("expected no content type when marshaling fails")
	}
}

func TestNoContentWritesStatusWithoutBody(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	if err := c.NoContent(); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("expected empty body, got %s", w.Body.String())
	}
}

func TestText(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.Text([]byte("hello world"))
	if err != nil {
		t.Fatal(err)
	}

	ct := w.Header().Get("Content-Type")
	if ct != "text/plain" {
		t.Errorf("expected text/plain, got %s", ct)
	}
	if w.Body.String() != "hello world" {
		t.Errorf("expected 'hello world', got %s", w.Body.String())
	}
}

func TestHTML(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.HTML([]byte("<h1>Title</h1>"))
	if err != nil {
		t.Fatal(err)
	}

	ct := w.Header().Get("Content-Type")
	if ct != "text/html" {
		t.Errorf("expected text/html, got %s", ct)
	}
	if w.Body.String() != "<h1>Title</h1>" {
		t.Errorf("expected '<h1>Title</h1>', got %s", w.Body.String())
	}
}

func TestRedirect(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	err := c.Redirect("/home")
	if err != nil {
		t.Fatal(err)
	}

	loc := w.Header().Get("Location")
	if loc != "/home" {
		t.Errorf("expected Location /home, got %s", loc)
	}
	if w.Code != http.StatusFound {
		t.Errorf("expected 302, got %d", w.Code)
	}
}

func TestBack(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Referer", "/previous")
	c := &Ctx{writer: w, request: r}

	err := c.Back()
	if err != nil {
		t.Fatal(err)
	}

	loc := w.Header().Get("Location")
	if loc != "/previous" {
		t.Errorf("expected /previous, got %s", loc)
	}
}

func TestError(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	c := &Ctx{writer: w, request: r}

	err := c.Error(http.StatusNotFound, errors.New("not found"))
	if err != nil {
		t.Fatal(err)
	}

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "not found") {
		t.Errorf("expected error message in body, got %s", w.Body.String())
	}
	// Said, not left to net/http to sniff on the wire, where middleware
	// reading the header never sees it.
	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
}

func TestErrorWantsJSON(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept", "application/json")
	c := &Ctx{writer: w, request: r}

	err := c.Error(http.StatusBadRequest, errors.New("bad request"))
	if err != nil {
		t.Fatal(err)
	}

	ct := w.Header().Get("Content-Type")
	if ct != "application/json" {
		t.Errorf("expected application/json, got %s", ct)
	}
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestGetSet(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	c := &Ctx{request: r}

	c.Set("user", "tanmay")
	val := c.Get("user")
	if val != "tanmay" {
		t.Errorf("expected 'tanmay', got %v", val)
	}
}

func TestGetSetNil(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	c := &Ctx{request: r}

	val := c.Get("nonexistent")
	if val != nil {
		t.Errorf("expected nil, got %v", val)
	}
}

func TestStatus(t *testing.T) {
	c := &Ctx{}

	if c.Status() != 0 {
		t.Errorf("expected 0, got %d", c.Status())
	}

	c.SetStatus(200)
	if c.Status() != 200 {
		t.Errorf("expected 200, got %d", c.Status())
	}
}

func TestWriteStatus(t *testing.T) {
	w := httptest.NewRecorder()
	c := &Ctx{writer: w}

	c.WriteStatus(http.StatusTeapot)
	if w.Code != http.StatusTeapot {
		t.Errorf("expected 418, got %d", w.Code)
	}
}

func TestCookieRoundTrip(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	c := &Ctx{writer: w, request: r}

	got := c.Cookie("test")
	if got != nil {
		t.Errorf("expected nil for missing cookie, got %v", got)
	}

	c.SetCookie(&http.Cookie{Name: "session", Value: "abc123"})

	r.Header.Set("Cookie", "session=abc123")
	got = c.Cookie("session")
	if got == nil || got.Value != "abc123" {
		t.Errorf("expected session cookie with abc123, got %v", got)
	}
}

func TestIsReading(t *testing.T) {
	tests := []struct {
		method string
		want   bool
	}{
		{"GET", true},
		{"HEAD", true},
		{"OPTIONS", true},
		{"POST", false},
		{"PUT", false},
		{"DELETE", false},
	}
	for _, tt := range tests {
		r := httptest.NewRequest(tt.method, "/", nil)
		c := &Ctx{request: r}
		if got := c.IsReading(); got != tt.want {
			t.Errorf("IsReading(%s) = %v, want %v", tt.method, got, tt.want)
		}
	}
}

func TestParam(t *testing.T) {
	r := httptest.NewRequest("GET", "/users/42", nil)
	r.SetPathValue("id", "42")
	c := &Ctx{request: r}

	if got := c.Param("id"); got != "42" {
		t.Errorf("expected 42, got %s", got)
	}
}

func TestQuery(t *testing.T) {
	r := httptest.NewRequest("GET", "/search?q=golang", nil)
	c := &Ctx{request: r}

	if got := c.Query("q"); got != "golang" {
		t.Errorf("expected golang, got %s", got)
	}
	if got := c.Query("missing"); got != "" {
		t.Errorf("expected empty, got %s", got)
	}
}

// An XHR sends Accept: */*, which reads as "wants JSON". Deciding the response
// shape from that meant a failed Inertia form came back as a JSON body, and
// the client threw "All Inertia requests must receive a valid Inertia
// response". The X-Inertia header is the reliable signal.
func TestIsInertiaDetectsTheHeader(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/login", nil)
	c := &Ctx{request: request}
	if c.isInertia() {
		t.Fatal("a request without the header is not an Inertia request")
	}

	request.Header.Set("X-Inertia", "true")
	if !c.isInertia() {
		t.Fatal("the X-Inertia header must be detected")
	}
}

// Back redirects to the Referer, but a client that sends none must still get a
// location it can follow rather than an empty one.
func TestBackFallsBackToTheCurrentPathWithoutAReferer(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/login", nil)
	c := &Ctx{request: request, writer: recorder}

	if err := c.Back(); err != nil {
		t.Fatal(err)
	}
	if got := recorder.Header().Get("Location"); got != "/login" {
		t.Fatalf("expected a usable location, got %q", got)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/login", nil)
	request.Header.Set("Referer", "http://example.com/register")
	c = &Ctx{request: request, writer: recorder}
	if err := c.Back(); err != nil {
		t.Fatal(err)
	}
	if got := recorder.Header().Get("Location"); got != "http://example.com/register" {
		t.Fatalf("a Referer must still win, got %q", got)
	}
}
