package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestApplicationOptionsAndEnvironmentHelpers(t *testing.T) {
	env := Configure(WithEnv(map[string]string{"APP_ENV": "testing"}))
	if env.Config().Env != "testing" || env.InProduction() {
		t.Fatal("environment helpers returned an unexpected result")
	}

	route := func(App) {}
	command := func(App) *cobra.Command { return &cobra.Command{Use: "sample"} }
	errMap := ErrMap{errors.New("sentinel"): func(Context) error { return nil }}
	configured := Configure(
		WithEnv(map[string]string{"APP_NAME": "demo"}),
		WithCommands([]Command{command}),
		WithPreBootCommands([]Command{command}),
		WithRoutes([]RouteCallback{route}),
		WithProviders([]Provider{ProviderFunc(func(*ProviderContext) error { return nil })}),
		WithErrMap(errMap),
	).(*application)
	if configured.Config().Name != "demo" || len(configured.commands) != 1 ||
		len(configured.preBootCommands) != 1 || len(configured.routeCallbacks) != 1 ||
		len(configured.providers) != 1 || len(configured.errMap) != 1 {
		t.Fatalf("options were not applied: %#v", configured)
	}
	if !reflect.DeepEqual(configured.WithCommands(nil), configured) {
		t.Fatal("WithCommands should return the application bootstrapper")
	}
	configured.WithPreBootCommands([]Command{command})
	configured.WithRoutes([]RouteCallback{route})
	configured.WithProviders(nil)
	configured.WithErrMap(nil)
	if len(configured.preBootCommands) != 2 || len(configured.routeCallbacks) != 2 || configured.errMap != nil {
		t.Fatal("bootstrap methods did not update the application")
	}
}

func TestMapErrorReturnsJSONOrEncodingError(t *testing.T) {
	encoded := M{"message": "missing"}.Error()
	if !json.Valid([]byte(encoded)) {
		t.Fatalf("M.Error() = %q, want JSON", encoded)
	}
	if got := (M{"unsupported": make(chan int)}).Error(); got == "" || got == "{}" {
		t.Fatalf("M.Error() for an unsupported value = %q", got)
	}
}

func TestPreBootCommandMatchingAndExecution(t *testing.T) {
	called := false
	command := func(App) *cobra.Command {
		return &cobra.Command{Use: "migrate", RunE: func(*cobra.Command, []string) error {
			called = true
			return nil
		}}
	}
	a := Configure(WithPreBootCommands([]Command{
		func(App) *cobra.Command { return nil },
		func(App) *cobra.Command { return &cobra.Command{Use: "   "} },
		command,
	})).(*application)
	if a.hasPreBootCommand(nil) || a.hasPreBootCommand([]string{"other"}) || !a.hasPreBootCommand([]string{"migrate", "up"}) {
		t.Fatal("pre-boot command matching returned an unexpected result")
	}
	if code := a.runPreBootCommand([]string{"migrate", "up"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("runPreBootCommand() = %d", code)
	}
	if !called {
		t.Fatal("pre-boot command did not run")
	}
}

func TestRouterRegistersEveryStandardMethod(t *testing.T) {
	r := newRouter()
	group := r.Group("/api")
	group.Get("/get", noopHandler)
	group.Post("/post", noopHandler)
	group.Put("/put", noopHandler)
	group.Patch("/patch", noopHandler)
	group.Delete("/delete", noopHandler)
	r.Connect("/connect", noopHandler)
	r.Head("/head", noopHandler)
	r.Options("/options", noopHandler)

	want := []struct{ method, path string }{
		{http.MethodGet, "/api/get"}, {http.MethodPost, "/api/post"},
		{http.MethodPut, "/api/put"}, {http.MethodPatch, "/api/patch"},
		{http.MethodDelete, "/api/delete"}, {http.MethodConnect, "/connect"},
		{http.MethodHead, "/head"}, {http.MethodOptions, "/options"},
	}
	routes := r.Routes()
	if len(routes) != len(want) {
		t.Fatalf("Routes() returned %d routes, want %d", len(routes), len(want))
	}
	for i, route := range routes {
		if route.Method != want[i].method || route.Path != want[i].path {
			t.Errorf("route %d = %s %s, want %s %s", i, route.Method, route.Path, want[i].method, want[i].path)
		}
	}
}

func TestEventRegistryGetReturnsCopyAndShutdownState(t *testing.T) {
	registry := newEventRegistry()
	if listeners, ok := registry.Get("missing"); ok || listeners != nil || registry.IsShutdown() {
		t.Fatal("empty event registry reported a listener or shutdown")
	}
	listener := EventListener(func(context.Context, any) error { return nil })
	registry.On("ready", listener)
	listeners, ok := registry.Get("ready")
	if !ok || len(listeners) != 1 {
		t.Fatalf("Get() = %#v, %v", listeners, ok)
	}
	listeners[0] = nil
	if again, _ := registry.Get("ready"); again[0] == nil {
		t.Fatal("Get() exposed the registry's backing listener slice")
	}
	if err := registry.Shutdown(context.Background()); err != nil || !registry.IsShutdown() {
		t.Fatalf("Shutdown() = %v, state=%v", err, registry.IsShutdown())
	}
}

func TestPathBasedImageRulesHandleValidInvalidAndMissingFiles(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, "valid.png")
	invalidPath := filepath.Join(dir, "invalid.png")
	if err := os.WriteFile(validPath, pngBytes(t, 10, 12), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invalidPath, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}

	valid := NewValidator()
	valid.Field("image", validPath).Dimensions(10, 12).MimeTypes([]string{"image/png"})
	if !valid.IsValid() {
		t.Fatalf("valid PNG path was rejected: %v", valid.Errors)
	}

	wrongDimensions := NewValidator()
	wrongDimensions.Field("image", validPath).Dimensions(12, 10)
	if wrongDimensions.IsValid() {
		t.Fatal("incorrect image dimensions were accepted")
	}

	wrongType := NewValidator()
	wrongType.Field("image", validPath).MimeTypes([]string{"image/jpeg"})
	if wrongType.IsValid() {
		t.Fatal("PNG passed a JPEG-only MIME rule")
	}

	undecodable := NewValidator()
	undecodable.Field("image", invalidPath).Dimensions(10, 12)
	if undecodable.IsValid() {
		t.Fatal("undecodable image passed Dimensions")
	}

	missing := filepath.Join(dir, "missing.png")
	unopenable := NewValidator()
	unopenable.Field("image", missing).Dimensions(10, 12).MimeTypes([]string{"image/png"})
	if unopenable.IsValid() || len(unopenable.Errors["image"]) != 2 {
		t.Fatalf("missing files did not produce both rule errors: %v", unopenable.Errors)
	}

	ignored := NewValidator()
	ignored.Field("image", []byte("not a path")).Dimensions(1, 1).MimeTypes([]string{"image/png"})
	if !ignored.IsValid() {
		t.Fatalf("non-path values should be ignored by path rules: %v", ignored.Errors)
	}
}

func TestForEachRejectsNonCollectionsAndEmptyCollections(t *testing.T) {
	for name, value := range map[string]any{
		"map":               map[string]string{"key": "value"},
		"empty slice":       []string{},
		"nil slice pointer": (*[]string)(nil),
	} {
		t.Run(name, func(t *testing.T) {
			v := NewValidator()
			v.Field("items", value).ForEach(func(field *vField) *vField { return field.Required() })
			if v.IsValid() {
				t.Fatal("invalid collection passed ForEach")
			}
		})
	}
	array := NewValidator()
	array.Field("items", [2]string{"first", "second"}).ForEach(func(field *vField) *vField { return field.Required() })
	if !array.IsValid() {
		t.Fatalf("array should be accepted by ForEach: %v", array.Errors)
	}
}

func TestSafeActiveURLTransportRejectsMalformedAndPrivateAddresses(t *testing.T) {
	transport := safeActiveURLTransport().(*http.Transport)
	ctx := context.Background()
	if _, err := transport.DialContext(ctx, "tcp", "malformed"); err == nil {
		t.Fatal("malformed host:port was accepted")
	}
	if _, err := transport.DialContext(ctx, "tcp", "127.0.0.1:80"); err == nil {
		t.Fatal("private loopback address was accepted")
	}
}

type contextServingDisk struct {
	Disk
	path    string
	openErr error
}

func (d *contextServingDisk) Exists(path string) (bool, error) {
	return path == "assets/report.txt", nil
}

func (d *contextServingDisk) Open(string) (*os.File, error) {
	if d.openErr != nil {
		return nil, d.openErr
	}
	return os.Open(d.path)
}

func TestContextStorageFileAndDownloadServeFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("stored contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	disk := &contextServingDisk{path: path}
	a := Configure()
	registerTestService[FileSystem](t, a, uploadTestFileSystem{disk: disk})

	w := httptest.NewRecorder()
	c := NewContext(a, w, httptest.NewRequest(http.MethodGet, "/", nil))
	if err := c.StorageFile("assets/report.txt", map[string][]string{"X-Storage": {"local"}}); err != nil {
		t.Fatalf("StorageFile: %v", err)
	}
	if w.Body.String() != "stored contents" || w.Header().Get("X-Storage") != "local" ||
		!strings.Contains(w.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("StorageFile response = %q, headers %v", w.Body.String(), w.Header())
	}

	w = httptest.NewRecorder()
	c = NewContext(a, w, httptest.NewRequest(http.MethodGet, "/", nil))
	if err := c.Download("assets/report.txt", "export.txt"); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if w.Body.String() != "stored contents" || w.Header().Get("Content-Type") != "application/octet-stream" ||
		w.Header().Get("Content-Disposition") != "attachment; filename=export.txt" {
		t.Fatalf("Download response = %q, headers %v", w.Body.String(), w.Header())
	}

	disk.openErr = errors.New("storage unavailable")
	w = httptest.NewRecorder()
	c = NewContext(a, w, httptest.NewRequest(http.MethodGet, "/", nil))
	_ = c.Download("assets/report.txt", "export.txt")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("failed Download status = %d, want 500", w.Code)
	}
}

func TestContextFormParsersReportMalformedAndMissingInput(t *testing.T) {
	for _, parse := range []struct {
		name string
		call func(*Ctx) error
	}{
		{name: "body", call: func(c *Ctx) error { _, err := c.Body(); return err }},
		{name: "form", call: func(c *Ctx) error { _, err := c.Form(); return err }},
	} {
		t.Run(parse.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("name=%ZZ"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			c := NewContext(nil, httptest.NewRecorder(), r)
			if err := parse.call(c); err == nil {
				t.Fatal("malformed form body was accepted")
			}
		})
	}

	boundary := "missing-file-boundary"
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("--"+boundary+"--\r\n"))
	r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	c := NewContext(nil, httptest.NewRecorder(), r)
	if _, _, err := c.FormFile("missing"); err == nil {
		t.Fatal("FormFile accepted a missing file field")
	}
	if c.HasFile("missing") {
		t.Fatal("HasFile reported a missing file field")
	}
}

type contextCoverageTranslator struct{}

func (contextCoverageTranslator) Get(string, ...map[string]any) string { return "translated" }
func (contextCoverageTranslator) Has(string) bool                      { return true }
func (contextCoverageTranslator) Locale() string                       { return "fr" }

func TestContextUsesRequestTranslatorForLocaleAndHTTPMessages(t *testing.T) {
	c := NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	translator := contextCoverageTranslator{}
	c.Set(translatorKey, Translator(translator))
	if c.T() != translator || c.Locale() != "fr" {
		t.Fatalf("request translation = %T, locale %q", c.T(), c.Locale())
	}
	message := HttpMessage{Status: http.StatusNotFound, Message: defaultHTTPMessage[http.StatusNotFound]}
	if got := c.translateHTTP(message); got != "translated" {
		t.Fatalf("translateHTTP() = %q", got)
	}
	message.Message = "specific not found"
	if got := c.translateHTTP(message); got != "specific not found" {
		t.Fatalf("custom HTTP message was replaced: %q", got)
	}
}

func TestUploadOnUsesTheExplicitSafeFilename(t *testing.T) {
	a := Configure()
	disk := &uploadRecordingDisk{}
	registerTestService[FileSystem](t, a, uploadTestFileSystem{disk: disk})
	c := NewContext(a, httptest.NewRecorder(), multipartRequest(t, "client-name.php", []byte("content")))
	file, err := c.UploadOn("uploads", "file", "avatars", "server-name.txt")
	if err != nil {
		t.Fatalf("UploadOn: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(file.Name()) })
	if disk.filename != "server-name.txt" {
		t.Fatalf("stored filename = %q, want explicit safe name", disk.filename)
	}
}

func TestPathsCommandPrintsProjectConfiguration(t *testing.T) {
	// config:paths prints the typed configuration's paths, read from the
	// environment the application was given.
	typed := Configure(WithEnv(map[string]string{"HANDLER_PATH": "./domain/handlers"}))
	var output bytes.Buffer
	command := &cobra.Command{}
	command.SetOut(&output)
	if err := pathsCommand(typed).RunE(command, nil); err != nil {
		t.Fatalf("paths command: %v", err)
	}
	var decoded ProjectPaths
	if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
		t.Fatalf("paths command output %q is not JSON: %v", output.String(), err)
	}
	if decoded.HandlerPath != "./domain/handlers" || decoded.ModelPath != "./internal/models" {
		t.Fatalf("command paths = %#v", decoded)
	}
}

// DTO_PATH moves where gen dto writes, and config:paths reports it as
// dto_path; unset, it is internal/dto.
func TestPathsCommandReportsTheDTOPath(t *testing.T) {
	for env, want := range map[string]string{"": "./internal/dto", "./domain/responses": "./domain/responses"} {
		values := map[string]string{}
		if env != "" {
			values["DTO_PATH"] = env
		}
		var output bytes.Buffer
		command := &cobra.Command{}
		command.SetOut(&output)
		if err := pathsCommand(Configure(WithEnv(values))).RunE(command, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), `"dto_path":"`+want+`"`) {
			t.Errorf("DTO_PATH=%q: config:paths printed %s, want dto_path %s", env, output.String(), want)
		}
	}
}

func TestGetTypedReturnsTheRegisteredService(t *testing.T) {
	registry := newServiceRegistry()
	registry.services[reflect.TypeFor[string]()] = registeredService{value: "ready", provider: "test"}
	if got, ok := GetTyped[string](ServiceView{registry: registry}); !ok || got != "ready" {
		t.Fatalf("GetTyped[string]() = %q, %v", got, ok)
	}
}
