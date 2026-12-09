package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/mail"
)

func server(t *testing.T, status int, body string, inspect func(*http.Request)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if inspect != nil {
			inspect(r)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func neverPermanent(int, []byte) (string, string, bool) { return "", "", false }

func TestPostSendsTheRequestAndDecodesTheReply(t *testing.T) {
	url := server(t, 200, `{"id":"abc"}`, func(r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Accept") != "application/json" || r.Header.Get("X-Key") != "secret" {
			t.Errorf("request = %s %v", r.Method, r.Header)
		}
		if body, _ := io.ReadAll(r.Body); string(body) != `{"a":1}` {
			t.Errorf("body = %s", body)
		}
	})
	var reply struct{ ID string }
	err := Post(context.Background(), Request{
		Provider: "test", URL: url, ContentType: "application/json",
		Body: []byte(`{"a":1}`), Header: http.Header{"X-Key": {"secret"}},
	}, &reply, neverPermanent)
	if err != nil || reply.ID != "abc" {
		t.Fatalf("Post() = %v, reply %+v", err, reply)
	}
}

// Accepted is accepted: an unreadable reply must not become a retry, which
// would deliver the message twice.
func TestAnAcceptedMessageWithAnUnreadableReplyIsASuccess(t *testing.T) {
	for _, body := range []string{"not json", ""} {
		var reply struct{ ID string }
		url := server(t, 202, body, nil)
		if err := Post(context.Background(), Request{Provider: "test", URL: url}, &reply, neverPermanent); err != nil {
			t.Errorf("Post() with reply %q = %v", body, err)
		}
	}

	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(failingReader{})}, nil
	})}
	if err := Post(context.Background(), Request{Provider: "test", URL: "http://x.test", Client: client}, nil, neverPermanent); err != nil {
		t.Errorf("Post() with a broken 2xx body = %v", err)
	}
}

func TestARefusalBecomesAnAPIError(t *testing.T) {
	url := server(t, 422, `{"message":"bad address"}`, nil)
	err := Post(context.Background(), Request{Provider: "test", URL: url}, nil,
		func(status int, body []byte) (string, string, bool) {
			if status != 422 || !strings.Contains(string(body), "bad address") {
				t.Errorf("refusal saw %d %s", status, body)
			}
			return "E1", "bad address", true
		})
	var refused *mail.APIError
	if !errors.As(err, &refused) || refused.Provider != "test" || refused.Status != 422 ||
		refused.Code != "E1" || refused.Message != "bad address" {
		t.Fatalf("Post() = %#v", err)
	}
	if !mail.IsPermanent(err) {
		t.Error("a refusal the provider called permanent was not marked")
	}
}

func TestATemporaryRefusalFallsBackToTheBody(t *testing.T) {
	url := server(t, 503, "  upstream unavailable \n", nil)
	err := Post(context.Background(), Request{Provider: "test", URL: url}, nil, neverPermanent)
	var refused *mail.APIError
	if !errors.As(err, &refused) || refused.Message != "upstream unavailable" || mail.IsPermanent(err) {
		t.Fatalf("Post() = %v", err)
	}
}

func TestTransportFailuresAreNeverPermanent(t *testing.T) {
	cases := map[string]Request{
		"a malformed url": {Provider: "test", URL: "://nope"},
		"a refused connection": {Provider: "test", URL: "http://x.test", Client: &http.Client{
			Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }),
		}},
		"an unreadable refusal": {Provider: "test", URL: "http://x.test", Client: &http.Client{
			Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 500, Body: io.NopCloser(failingReader{})}, nil
			}),
		}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			err := Post(context.Background(), req, nil, func(int, []byte) (string, string, bool) { return "", "", true })
			if err == nil || mail.IsPermanent(err) || !strings.Contains(err.Error(), "mail: test") {
				t.Fatalf("Post() = %v", err)
			}
		})
	}
}

func TestPermanentStatus(t *testing.T) {
	for status, want := range map[int]bool{
		400: true, 413: true, 422: true,
		401: false, 403: false, 404: false, 408: false, 429: false, 500: false, 503: false,
	} {
		if PermanentStatus(status) != want {
			t.Errorf("PermanentStatus(%d) = %v", status, !want)
		}
	}
}

func TestDefaultClientAndBasic(t *testing.T) {
	if DefaultClient().Timeout == 0 {
		t.Error("the default client has no timeout")
	}
	if got := Basic("api", "key"); got != "Basic YXBpOmtleQ==" {
		t.Errorf("Basic() = %q", got)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
