package apptest

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResponseAssertionsOnACompleteResponse(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/account", nil)
	page := &Response{
		t:        t,
		Response: &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/home"}}},
		Body:     []byte(`<html data-server-rendered="true"><head><title>Account</title><meta name="description" content="Profile"></head><body><p>Welcome</p><script type="application/json">{"user":{"id":7},"items":[{"name":"Ada"}]}</script></body></html>`),
		request:  req,
	}
	page.Header.Add("Set-Cookie", "session=active; Path=/; HttpOnly")
	page.Header.Add("Set-Cookie", "expired=; Max-Age=0; Path=/")

	if got := page.Text(); got != string(page.Body) {
		t.Fatalf("Text() = %q, want response body", got)
	}
	page.AssertStatus(http.StatusFound).
		AssertRedirect("/home").
		AssertHeader("Location", "/home").
		AssertCookie("session").
		AssertCookieExpired("expired").
		AssertSee("Welcome").
		AssertDontSee("password").
		AssertHeadContains("<title>Account</title>", `name="description"`).
		AssertServerRendered()

	json := &Response{
		t:        t,
		Response: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)},
		Body:     []byte(`{"user":{"id":7},"items":[{"name":"Ada"}]}`),
		request:  req,
	}
	json.AssertJSONPath("user.id", 7).
		AssertJSONPath("items.0.name", "Ada").
		AssertJSONPathAbsent("user.password")

	if got := json.JSONValue("items.0.name"); got != "Ada" {
		t.Fatalf("JSONValue() = %#v, want Ada", got)
	}
}
