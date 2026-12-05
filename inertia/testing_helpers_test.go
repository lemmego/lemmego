package inertia

import (
	"strings"
	"testing"
)

func TestAssertableReadsJSONAndHTMLPageResponses(t *testing.T) {
	pageJSON := `{"component":"Dashboard","props":{"user":{"id":7}},"url":"/dashboard","version":"assets-1","encryptHistory":true,"clearHistory":true,"deferredProps":{"default":["stats"]},"mergeProps":["items"],"prependProps":["alerts"],"deepMergeProps":["settings"],"matchPropsOn":["items.id"],"scrollProps":{"items":{"data":"items"}}}`

	fromReader := AssertFromReader(t, strings.NewReader(pageJSON))
	fromReader.AssertComponent("Dashboard")
	fromReader.AssertVersion("assets-1")
	fromReader.AssertURL("/dashboard")
	fromReader.AssertProps(map[string]any{"user": map[string]any{"id": float64(7)}})
	fromReader.AssertEncryptHistory(true)
	fromReader.AssertClearHistory(true)
	fromReader.AssertMergeProps([]string{"items"})
	fromReader.AssertDeferredProps(map[string][]string{"default": {"stats"}})

	if fromReader.Component() != "Dashboard" || fromReader.Version() != "assets-1" || fromReader.URL() != "/dashboard" {
		t.Fatal("page getters did not reflect the parsed response")
	}
	if fromReader.Props()["user"] == nil || !fromReader.EncryptHistory() || !fromReader.ClearHistory() {
		t.Fatal("props or history flags were not parsed")
	}
	if got := fromReader.MergeProps(); len(got) != 1 || got[0] != "items" {
		t.Fatalf("MergeProps() = %#v", got)
	}
	if got := fromReader.PrependProps(); len(got) != 1 || got[0] != "alerts" {
		t.Fatalf("PrependProps() = %#v", got)
	}
	if got := fromReader.DeepMergeProps(); len(got) != 1 || got[0] != "settings" {
		t.Fatalf("DeepMergeProps() = %#v", got)
	}
	if got := fromReader.MatchPropsOn(); len(got) != 1 || got[0] != "items.id" {
		t.Fatalf("MatchPropsOn() = %#v", got)
	}
	if got := fromReader.DeferredProps(); len(got["default"]) != 1 || got["default"][0] != "stats" {
		t.Fatalf("DeferredProps() = %#v", got)
	}
	if got := fromReader.ScrollProps()["items"]["data"]; got != "items" {
		t.Fatalf("ScrollProps() items.data = %#v", got)
	}

	html := `<html><body><script data-page="true">` + pageJSON + `</script></body></html>`
	fromHTML := AssertFromString(t, html)
	fromHTML.AssertComponent("Dashboard")
	fromBytes := AssertFromBytes(t, []byte(pageJSON))
	fromBytes.AssertURL("/dashboard")
}
