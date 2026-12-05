package inertia

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"reflect"
	"testing"
	"time"

	gonertia "github.com/romsar/gonertia/v3"
	"lemmego.org/app"
	"lemmego.org/config"
)

func TestPropTypesAndConversion(t *testing.T) {
	if Optional("lazy").Prop() != "lazy" || Always("global").Prop() != "global" || Once("once").Prop() != "once" {
		t.Fatal("simple prop wrappers returned an unexpected value")
	}
	deferred := Defer([]string{"later"}).Merge()
	if deferred.Prop().([]string)[0] != "later" || deferred.Group != "default" || !deferred.merge {
		t.Fatalf("deferred prop = %#v", deferred)
	}
	if got := Defer("grouped", "sidebar"); got.Group != "sidebar" {
		t.Fatalf("deferred group = %q", got.Group)
	}

	merged := Merge([]int{2}).MatchOn("id").Append("items").Prepend("history")
	deep := DeepMerge(map[string]any{"key": "value"})
	if merged.Prop().([]int)[0] != 2 || deep.Prop().(map[string]any)["key"] != "value" || !deep.deepMerge {
		t.Fatal("merge prop wrappers returned unexpected values")
	}
	if got := Scroll([]int{1}, WithWrapper("rows"), WithMetadata(ScrollMetadata{PageName: "page", CurrentPage: 2})); got.Wrapper != "rows" || got.Metadata.PageName != "page" || got.Metadata.CurrentPage != 2 {
		t.Fatalf("scroll prop = %#v", got)
	}

	props := toGonertiaProps(map[string]any{
		"optional": Optional("lazy"), "always": Always("global"), "once": Once("first"),
		"defer": deferred, "merge": merged, "deep": deep,
		"scroll": Scroll([]int{1}, WithWrapper("rows")), "plain": "value",
	})
	wantTypes := map[string]reflect.Type{
		"optional": reflect.TypeOf(gonertia.Optional("")), "always": reflect.TypeOf(gonertia.Always("")),
		"once": reflect.TypeOf(gonertia.Once("")), "plain": reflect.TypeOf(""),
	}
	for key, want := range wantTypes {
		if got := reflect.TypeOf(props[key]); got != want {
			t.Errorf("converted %q prop type = %v, want %v", key, got, want)
		}
	}
	for _, key := range []string{"defer", "merge", "deep", "scroll"} {
		if props[key] == nil {
			t.Errorf("converted %q prop is nil", key)
		}
	}
}

type coverageJSONMarshaller struct{}

func (coverageJSONMarshaller) Decode(r io.Reader, v any) error { return nil }
func (coverageJSONMarshaller) Marshal(v any) ([]byte, error)   { return []byte("{}"), nil }

type coverageLogger struct{}

func (coverageLogger) Printf(string, ...any) {}
func (coverageLogger) Println(...any)        {}

func TestAllInertiaOptionsApplyTheirConfiguration(t *testing.T) {
	var embedded fs.FS
	client := &http.Client{Timeout: time.Second}
	marshaller := coverageJSONMarshaller{}
	logger := coverageLogger{}
	provider := NewFlash()

	cfg := Config{}
	options := []Option{
		WithVersion("v1"), WithVersionFromFile("manifest.json"), WithSSR(), WithoutSSR(),
		WithStrictSSR(false), WithSSRProbeComponent("Health"), WithSSRAt("http://renderer"),
		WithSSRURL("http://pinned-renderer"), WithFlashProvider(provider), WithContainerID("root"),
		WithEncryptHistory(), WithVersionFromFileFS(embedded, "assets/version"),
		WithJSONMarshaller(marshaller), WithLogger(logger), WithSSRHTTPClient(client),
		WithSSRTimeout(3 * time.Second), WithVite(),
	}
	for _, option := range options {
		option.Apply(&cfg)
	}
	if cfg.Version != "v1" || cfg.VersionFromFile != "manifest.json" || cfg.SSREnabled != true ||
		cfg.SSRURL != "http://pinned-renderer" || cfg.StrictSSR == nil || *cfg.StrictSSR ||
		cfg.SSRProbeComponent != "Health" || cfg.FlashProvider != provider || cfg.ContainerID != "root" ||
		!cfg.EncryptHistory || cfg.VersionFS != embedded || cfg.VersionFSPath != "assets/version" ||
		cfg.JSONMarshaller != marshaller || cfg.Logger != logger || cfg.SSRHTTPClient != client ||
		cfg.SSRTimeout != 3*time.Second || !cfg.ViteEnabled || cfg.ViteCfg == nil {
		t.Fatalf("options did not populate config: %#v", cfg)
	}

	if got := configString(app.Configure(app.WithConfig(config.M{"inertia": config.M{"version": "asset-v2"}})), "inertia.version"); got != "asset-v2" {
		t.Fatalf("configString() = %q", got)
	}
	if got := configString(app.Configure(), "inertia.version"); got != "" {
		t.Fatalf("missing configString() = %q", got)
	}
}

func TestInertiaContextDataHelpersRoundTrip(t *testing.T) {
	ctx := context.Background()
	ctx = SetValidationErrors(ctx, ValidationErrors{"email": []string{"invalid"}})
	ctx = SetValidationError(ctx, "name", "required")
	if errs := GetValidationErrors(ctx); len(errs) != 2 {
		t.Fatalf("validation errors = %#v", errs)
	}
	ctx = SetFlash(ctx, Flash{"notice": "saved"})
	ctx = AddFlash(ctx, Flash{"count": 2})
	ctx = SetFlashValue(ctx, "status", "ok")
	if flash := GetFlash(ctx); flash["notice"] != "saved" || flash["count"] != 2 || flash["status"] != "ok" {
		t.Fatalf("flash data = %#v", flash)
	}
	ctx = SetProps(ctx, map[string]any{"app": "FieldBubble"})
	ctx = SetProp(ctx, "worker", "Ada")
	if props := GetProps(ctx); props["app"] != "FieldBubble" || props["worker"] != "Ada" {
		t.Fatalf("props = %#v", props)
	}
	ctx = SetTemplateData(ctx, map[string]any{"title": "Overview"})
	ctx = SetTemplateDatum(ctx, "locale", "en")
	if data := GetTemplateData(ctx); data["title"] != "Overview" || data["locale"] != "en" {
		t.Fatalf("template data = %#v", data)
	}
	if len(GetValidationErrors(context.Background())) != 0 || len(GetFlash(context.Background())) != 0 || len(GetProps(context.Background())) != 0 || len(GetTemplateData(context.Background())) != 0 {
		t.Fatal("empty context helpers should return empty values")
	}
	_ = SetEncryptHistory(ctx, false)
	_ = ClearHistory(ctx)
}
