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

// An embedded renderer prefers a hand-written text part exactly as the disk
// one does. It used to ignore .gotxt entirely, so moving templates into an
// embed.FS silently swapped every hand-written text part for a derived one.
func TestEmbeddedRendererPrefersAHandWrittenTextPart(t *testing.T) {
	fsys := fstest.MapFS{
		"mail/welcome.gohtml":    {Data: []byte(`<p>Hello {{.Name}}</p>`)},
		"mail/welcome.gotxt":     {Data: []byte(`Hello {{.Name}}, in plain text`)},
		"mail/fr/welcome.gohtml": {Data: []byte(`<p>Bonjour {{.Name}}</p>`)},
		"mail/de/welcome.gohtml": {Data: []byte(`<p>Hallo {{.Name}}</p>`)},
		"mail/de/welcome.gotxt":  {Data: []byte(`Hallo {{.Name}}, als Text`)},
		"mail/other.gohtml":      {Data: []byte(`<p>Other</p>`)},
	}
	renderer := FSRenderer(fsys, "mail").(*embeddedRenderer)
	data := map[string]string{"Name": "Ada"}

	if _, text, err := renderer.Render("welcome", data); err != nil || text != "Hello Ada, in plain text" {
		t.Errorf("Render() text = %q (%v)", text, err)
	}
	// A template with no .gotxt of its own still derives one.
	if _, text, err := renderer.Render("other", data); err != nil || text != "Other" {
		t.Errorf("Render(other) text = %q (%v)", text, err)
	}
	// A translated text part wins in its own language…
	if html, text, err := renderer.RenderIn("de", "welcome", data); err != nil ||
		!strings.Contains(html, "Hallo Ada") || text != "Hallo Ada, als Text" {
		t.Errorf("RenderIn(de) = (%q, %q, %v)", html, text, err)
	}
	// …and a language with only a translated HTML body keeps the base text
	// part, as the disk renderer does, rather than dropping to a derived one.
	if html, text, err := renderer.RenderIn("fr", "welcome", data); err != nil ||
		!strings.Contains(html, "Bonjour Ada") || text != "Hello Ada, in plain text" {
		t.Errorf("RenderIn(fr) = (%q, %q, %v)", html, text, err)
	}
}

func TestEmbeddedRendererReportsMissingTemplatesAndBadLocales(t *testing.T) {
	empty := FSRenderer(fstest.MapFS{}, "mail")
	if _, _, err := empty.Render("welcome", nil); err == nil {
		t.Error("Render() over an empty FS was accepted")
	}
	if _, _, err := empty.(LocaleRenderer).RenderIn("fr", "welcome", nil); err == nil {
		t.Error("RenderIn() over an empty FS was accepted")
	}

	renderer := FSRenderer(fstest.MapFS{"mail/a.gohtml": {Data: []byte("a")}}, "mail").(LocaleRenderer)
	if _, _, err := renderer.RenderIn("../etc", "a", nil); err == nil {
		t.Error("a locale escaping the templates directory was accepted")
	}
}
