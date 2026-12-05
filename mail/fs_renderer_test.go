package mail

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedRendererAppliesLocaleAndFallsBackToBaseTemplates(t *testing.T) {
	fsys := fstest.MapFS{
		"mail/welcome.gohtml":    {Data: []byte(`<p>Hello {{.Name}}</p>`)},
		"mail/fr/welcome.gohtml": {Data: []byte(`<p>Bonjour {{.Name}}</p>`)},
		"mail/fallback.gohtml":   {Data: []byte(`<p>Base {{.Name}}</p>`)},
	}
	renderer := FSRenderer(fsys, "mail").(*embeddedRenderer)

	html, text, err := renderer.RenderIn("fr", "welcome", map[string]string{"Name": "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "Bonjour Ada") || !strings.Contains(text, "Bonjour Ada") {
		t.Fatalf("localized result = (%q, %q)", html, text)
	}

	html, text, err = renderer.RenderIn("es", "fallback", map[string]string{"Name": "Grace"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "Base Grace") || !strings.Contains(text, "Base Grace") {
		t.Fatalf("base fallback result = (%q, %q)", html, text)
	}
}
