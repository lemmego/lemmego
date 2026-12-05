package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMethodOverride(t *testing.T) {
	tests := []struct {
		name, method, body, header, want string
	}{
		{"body wins", http.MethodPost, "_method=delete", "PATCH", http.MethodDelete},
		{"header fallback", http.MethodPost, "", "patch", http.MethodPatch},
		{"invalid method ignored", http.MethodPost, "_method=CONNECT", "", http.MethodPost},
		{"only post changes", http.MethodGet, "_method=DELETE", "", http.MethodGet},
		{"no override", http.MethodPost, "value=1", "", http.MethodPost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "/", strings.NewReader(tt.body))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tt.header != "" {
				r.Header.Set("X-HTTP-Method-Override", tt.header)
			}
			var got string
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Method
				_, _ = io.WriteString(w, "ok")
			})
			w := httptest.NewRecorder()
			MethodOverride(next).ServeHTTP(w, r)
			if got != tt.want || w.Body.String() != "ok" {
				t.Fatalf("downstream saw %s and body %q, want %s and ok", got, w.Body.String(), tt.want)
			}
		})
	}
}
