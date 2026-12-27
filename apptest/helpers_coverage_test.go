package apptest

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

func TestAppAccessorsReturnTheirConfiguredValues(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	a := &App{t: t, handler: handler, cachePrefix: "test:", cacheDir: "/tmp/cache"}
	gotHandler, ok := a.Handler().(http.HandlerFunc)
	if !ok || gotHandler == nil || a.App() != nil {
		t.Fatal("App accessors returned unexpected values")
	}
	if a.CachePrefix() != "test:" || a.CacheDir() != "/tmp/cache" {
		t.Fatalf("cache accessors = %q, %q", a.CachePrefix(), a.CacheDir())
	}
	if first, second := a.Ctx(), a.Ctx(); first != second || first.Err() != nil {
		t.Fatal("Ctx should return the same active test context")
	}
}

func TestBridgedJarUsesTheAppsCookieIdentity(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("http://apptest.local")
	bridge := &bridgedJar{app: &App{jar: jar}, base: base}
	cookieURL, _ := url.Parse("http://127.0.0.1:50000")
	bridge.SetCookies(cookieURL, []*http.Cookie{{Name: "session", Value: "abc", Path: "/"}})

	cookies := bridge.Cookies(cookieURL)
	if len(cookies) != 1 || cookies[0].Name != "session" || cookies[0].Value != "abc" {
		t.Fatalf("Cookies = %v, want the app session cookie", cookies)
	}
}

func TestResponseExcerptBoundsLongBodies(t *testing.T) {
	short := &Response{Body: []byte("short")}
	if got := short.excerpt(); got != "short" {
		t.Fatalf("short excerpt = %q", got)
	}
	long := &Response{Body: []byte(strings.Repeat("x", 1300))}
	got := long.excerpt()
	if len(got) >= len(long.Body) || !strings.HasSuffix(got, "… (100 more bytes)") {
		t.Fatalf("long excerpt length=%d, ending=%q", len(got), got[len(got)-24:])
	}
}

func TestDropLiveScratchHandlesAnEmptyRegistry(t *testing.T) {
	scratchRegistry.mu.Lock()
	previous := scratchRegistry.live
	scratchRegistry.live = nil
	scratchRegistry.mu.Unlock()
	t.Cleanup(func() {
		scratchRegistry.mu.Lock()
		scratchRegistry.live = previous
		scratchRegistry.mu.Unlock()
	})
	dropLiveScratch()
}
