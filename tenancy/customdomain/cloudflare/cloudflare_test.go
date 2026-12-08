package cloudflare_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/tenancy/customdomain"
	"lemmego.org/tenancy/customdomain/cloudflare"
)

func TestNewRequiresCredentialsAndAcceptsCustomHTTPClient(t *testing.T) {
	for _, cfg := range []cloudflare.Config{{}, {APIToken: "token"}, {ZoneID: "zone"}} {
		if _, err := cloudflare.New(cfg); err == nil {
			t.Errorf("New(%+v) succeeded without both credentials", cfg)
		}
	}
	if _, err := cloudflare.New(cloudflare.Config{APIToken: "token", ZoneID: "zone"}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestCloudflareEdgeCreatesFindsUpdatesAndDeletesHostnames(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("headers = %+v", r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			var body struct {
				Hostname string `json:"hostname"`
				SSL      struct {
					Method string `json:"method"`
					Type   string `json:"type"`
				} `json:"ssl"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create: %v", err)
			}
			if body.Hostname != "portal.example.com" || body.SSL.Method != "http" || body.SSL.Type != "dv" || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("create body = %+v", body)
			}
			_, _ = fmt.Fprint(w, `{"success":true,"result":{"id":"h-1","hostname":"portal.example.com","status":"pending","ownership_verification":{"name":"_cf.portal","value":"token"},"ssl":{"method":"txt"}}}`)
		case http.MethodGet:
			if strings.Contains(r.URL.RawQuery, "hostname=") {
				_, _ = fmt.Fprint(w, `{"success":true,"result":[{"id":"h-1","hostname":"portal.example.com","status":"pending","ssl":{"method":"http"}}]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"success":true,"result":{"id":"h-1","hostname":"portal.example.com","status":"active","ownership_verification":{"name":"_cf.portal","value":"old"},"ssl":{"method":"http"}}}`)
		case http.MethodPatch:
			var body struct {
				SSL struct {
					Method string `json:"method"`
				} `json:"ssl"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.SSL.Method != "http" {
				t.Errorf("patch body = %+v", body)
			}
			_, _ = fmt.Fprint(w, `{"success":true,"result":{"id":"h-1","hostname":"portal.example.com","status":"pending","ssl":{"method":"http"}}}`)
		case http.MethodDelete:
			_, _ = fmt.Fprint(w, `{"success":true,"result":null}`)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()
	edge, err := cloudflare.New(cloudflare.Config{APIToken: "token", ZoneID: "zone/one", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}

	created, err := edge.Create(context.Background(), "portal.example.com")
	if err != nil || created.ID != "h-1" || created.SSLMethod != "txt" || created.OwnershipTXTValue != "token" {
		t.Fatalf("created hostname = %+v, %v", created, err)
	}
	found, ok, err := edge.Find(context.Background(), "portal.example.com")
	if err != nil || !ok || found.ID != "h-1" {
		t.Fatalf("found hostname = %+v, %v, %v", found, ok, err)
	}
	got, err := edge.Get(context.Background(), "h-1")
	if err != nil || !got.Active() || got.OwnershipTXTValue != "" {
		t.Fatalf("active hostname = %+v, %v", got, err)
	}
	updated, err := edge.SetSSLMethod(context.Background(), "h-1", "http")
	if err != nil || updated.SSLMethod != "http" {
		t.Fatalf("updated hostname = %+v, %v", updated, err)
	}
	if err := edge.Delete(context.Background(), "h-1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if len(requests) != 5 {
		t.Fatalf("requests = %v", requests)
	}
	if !strings.Contains(requests[0], "/zones/zone%2Fone/custom_hostnames") || !strings.Contains(requests[1], "hostname=portal.example.com") {
		t.Errorf("escaped paths/query = %v", requests[:2])
	}
}

func TestCloudflareEdgeMapsNotFoundAndReportsMalformedOrRejectedResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"not found", ``, http.StatusNotFound},
		{"api error", `{"success":false,"errors":[{"code":1000,"message":"bad token"}]}`, http.StatusUnauthorized},
		{"malformed json", `{`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			edge, _ := cloudflare.New(cloudflare.Config{APIToken: "token", ZoneID: "zone", BaseURL: server.URL})
			_, err := edge.Get(context.Background(), "missing")
			if err == nil {
				t.Fatal("Get succeeded")
			}
			if tc.name == "not found" && !errors.Is(err, customdomain.ErrNotFound) {
				t.Fatalf("404 error = %v", err)
			}
		})
	}
	t.Run("delete is idempotent for missing hostname", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
		defer server.Close()
		edge, _ := cloudflare.New(cloudflare.Config{APIToken: "token", ZoneID: "zone", BaseURL: server.URL})
		if err := edge.Delete(context.Background(), "missing"); err != nil {
			t.Fatalf("Delete of missing hostname returned %v", err)
		}
	})
	t.Run("empty search result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"success":true,"result":[]}`) }))
		defer server.Close()
		edge, _ := cloudflare.New(cloudflare.Config{APIToken: "token", ZoneID: "zone", BaseURL: server.URL})
		_, found, err := edge.Find(context.Background(), "missing.example.com")
		if err != nil || found {
			t.Fatalf("Find = found %v, err %v", found, err)
		}
	})
}
