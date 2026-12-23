package res

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
)

// A page loaded from disk can use {{ t }} and {{ choice }}: they are
// registered when the page is parsed, as csrf is, and answer with the
// request's translator when it renders — or with the key when there is none.
func TestLoadedTemplatesTranslate(t *testing.T) {
	dir := t.TempDir()
	page := `{{ t "greeting" "name" .name }}|{{ choice "items" .n }}|{{ csrf }}`
	if err := os.WriteFile(filepath.Join(dir, "hello.page.gohtml"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadTemplates(dir); err != nil {
		t.Fatalf("a page using t and choice did not load: %v", err)
	}

	data := map[string]any{"name": "Ada", "n": 3}
	if got := render(t, nil, "hello.page.gohtml", data); got != "greeting|items|" {
		t.Fatalf("without a translator: %q", got)
	}
	if got := render(t, newRequest("", "fr"), "hello.page.gohtml", data); got != "fr:greeting|fr:items#3|" {
		t.Fatalf("with a translator: %q", got)
	}

	// Many requests at once, in different languages, on the pooled copies.
	locales := []string{"", "en", "fr", "de"}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				locale := locales[(worker+i)%len(locales)]
				want := "greeting|items|"
				if locale != "" {
					want = fmt.Sprintf("%s:greeting|%s:items#3|", locale, locale)
				}
				var ctx app.Context
				if locale != "" {
					ctx = newRequest("", locale)
				}
				var out strings.Builder
				if err := NewTemplate(ctx, "hello.page.gohtml").WithData(data).Render(&out); err != nil {
					errs <- err
					return
				}
				if out.String() != want {
					errs <- fmt.Errorf("worker %d render %d in %q: %q, want %q", worker, i, locale, out.String(), want)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
