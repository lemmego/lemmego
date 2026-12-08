package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestValidateMarketplaceURLAndEndpoint(t *testing.T) {
	for _, raw := range []string{"https://marketplace.example", "https://marketplace.example/"} {
		parsed, err := validateMarketplaceURL(raw)
		if err != nil || parsed.Scheme != "https" {
			t.Errorf("validateMarketplaceURL(%q) = %#v, %v", raw, parsed, err)
		}
	}
	if parsed, err := validateMarketplaceURL("http://localhost:8080/base/"); err != nil || parsed.Path != "/base" {
		t.Fatalf("localhost marketplace URL = %#v, %v", parsed, err)
	}
	for _, raw := range []string{
		"", "http://marketplace.example", "ftp://marketplace.example", "https://user:pass@marketplace.example",
		"https://marketplace.example?token=secret", "https://marketplace.example/#fragment",
	} {
		if _, err := validateMarketplaceURL(raw); err == nil {
			t.Errorf("validateMarketplaceURL(%q) succeeded", raw)
		}
	}
	base, _ := url.Parse("https://marketplace.example/root/")
	if got := endpoint(base, "/api/plugins"); got != "https://marketplace.example/root/api/plugins" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestMarketplaceDeviceFlowRequestsAndErrors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantToken   string
		wantErr     string
		wantSlow    bool
		wantPending bool
	}{
		{name: "approved", status: http.StatusOK, body: `{"access_token":"token"}`, wantToken: "token"},
		{name: "pending", status: http.StatusBadRequest, body: `{"error":"authorization_pending"}`, wantPending: true},
		{name: "slow down", status: http.StatusBadRequest, body: `{"error":"slow_down"}`, wantSlow: true},
		{name: "denied", status: http.StatusBadRequest, body: `{"error":"access_denied","error_description":"user denied"}`, wantErr: "marketplace authorization failed: user denied"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oauth/token" || r.Method != http.MethodPost {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				_ = r.ParseForm()
				if r.Form.Get("client_id") != "cli" || r.Form.Get("device_code") != "device" {
					t.Errorf("unexpected device token form: %#v", r.Form)
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			oldClient := marketplaceHTTPClient
			marketplaceHTTPClient = server.Client()
			t.Cleanup(func() { marketplaceHTTPClient = oldClient })
			base, _ := url.Parse(server.URL)
			token, err := requestMarketplaceToken(context.Background(), base, "cli", "device")
			if token != test.wantToken {
				t.Errorf("token = %q; want %q", token, test.wantToken)
			}
			if test.wantErr != "" && (err == nil || err.Error() != test.wantErr) {
				t.Errorf("error = %v; want %q", err, test.wantErr)
			}
			if test.wantPending && (err != nil || token != "") {
				t.Errorf("pending response = %q, %v", token, err)
			}
			if test.wantSlow && !errors.Is(err, errDeviceSlowDown) {
				t.Errorf("slow-down response error = %v", err)
			}
		})
	}
}

func TestMarketplaceApprovalAndPluginLookup(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "approved", status: http.StatusOK, body: `{"release":{"module":"example.com/acme/plugin","version":"v1.2.3"}}`},
		{name: "not published", status: http.StatusNotFound, body: `{}`, wantErr: "is not approved"},
		{name: "different release", status: http.StatusOK, body: `{"release":{"module":"example.com/other/plugin","version":"v1.2.3"}}`, wantErr: "different plugin module or version"},
		{name: "bad response", status: http.StatusOK, body: `not-json`, wantErr: "reading marketplace release approval"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/marketplace/plugin-releases/resolve" || r.URL.Query().Get("module") != "example.com/acme/plugin" || r.URL.Query().Get("version") != "v1.2.3" {
					t.Errorf("unexpected approval request: %s", r.URL.String())
				}
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			oldClient := marketplaceHTTPClient
			marketplaceHTTPClient = server.Client()
			t.Cleanup(func() { marketplaceHTTPClient = oldClient })
			base, _ := url.Parse(server.URL)
			err := resolveApprovedMarketplaceRelease(context.Background(), base, "example.com/acme/plugin", "v1.2.3")
			if test.wantErr == "" && err != nil {
				t.Fatalf("resolve approved release: %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v; want substring %q", err, test.wantErr)
			}
		})
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer access" {
			t.Errorf("plugin list request missing auth: %s %v", r.Method, r.Header)
		}
		_, _ = io.WriteString(w, `{"plugins":[{"id":9,"identity":"other","slug":"billing"},{"id":42,"identity":"billing","slug":"renamed-billing"}]}`)
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	base, _ := url.Parse(server.URL)
	id, err := marketplacePluginID(context.Background(), base, "access", "billing")
	if err != nil || id != 42 {
		t.Fatalf("marketplacePluginID = %d, %v", id, err)
	}
	if _, err := marketplacePluginID(context.Background(), base, "access", "missing"); err == nil || !strings.Contains(err.Error(), "no plugin listing") {
		t.Fatalf("missing marketplace plugin returned %v", err)
	}
}

func TestMarketplaceFormJSONAndReleaseUpload(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "source.zip")
	if err := os.WriteFile(archive, []byte("zip-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/form" {
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("unexpected form request: %s %v", r.Method, r.Header)
			}
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "device" {
				t.Errorf("unexpected form body: %v", r.Form)
			}
			_, _ = io.WriteString(w, `{"access_token":"ok"}`)
			return
		}
		if r.URL.Path == "/api/cli/plugins/42/releases" {
			mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "multipart/form-data" {
				t.Errorf("multipart content type = %q, %v", r.Header.Get("Content-Type"), err)
			}
			reader := multipart.NewReader(r.Body, params["boundary"])
			fields := map[string]string{}
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("read upload part: %v", err)
					break
				}
				data, _ := io.ReadAll(part)
				if part.FormName() == "source" {
					if part.FileName() != "source.zip" || string(data) != "zip-bytes" {
						t.Errorf("uploaded source = %q (%q)", part.FileName(), data)
					}
				} else {
					fields[part.FormName()] = string(data)
				}
			}
			if fields["version"] != "v1.2.3" || fields["code"] != "123456" {
				t.Errorf("upload fields = %#v", fields)
			}
			if r.Header.Get("Authorization") != "Bearer token" {
				t.Errorf("upload authorization = %q", r.Header.Get("Authorization"))
			}
			w.WriteHeader(http.StatusCreated)
			return
		}
		http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	base, _ := url.Parse(server.URL)
	form := url.Values{"grant_type": {"device"}}
	var response struct {
		AccessToken string `json:"access_token"`
	}
	if err := postMarketplaceForm(context.Background(), base, "/form", form, "token", &response); err != nil || response.AccessToken != "ok" {
		t.Fatalf("postMarketplaceForm = %#v, %v", response, err)
	}
	if err := submitMarketplaceRelease(context.Background(), base, "token", 42, "v1.2.3", "123456", archive); err != nil {
		t.Fatal(err)
	}
	badRequest, _ := http.NewRequest(http.MethodGet, server.URL+"/bad", nil)
	if err := doMarketplaceJSON(badRequest, nil); err == nil || !strings.Contains(err.Error(), "400 Bad Request") {
		t.Fatalf("marketplace error response = %v", err)
	}
	if _, _, err := releaseUploadBody("v1", "code", filepath.Join(t.TempDir(), "missing.zip")); err == nil {
		t.Fatal("releaseUploadBody succeeded for missing archive")
	}
}

func TestDeviceAuthorizationPromptAndCancellation(t *testing.T) {
	base, _ := url.Parse("https://marketplace.example")
	device := deviceAuthorization{VerificationURI: "https://marketplace.example/device", UserCode: "ABCD-EFGH"}
	var output bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&output)
	cmd.SetIn(strings.NewReader(""))
	if err := printDeviceAuthorization(cmd, base, device); err != nil || !strings.Contains(output.String(), "ABCD-EFGH") {
		t.Fatalf("printDeviceAuthorization = %q, %v", output.String(), err)
	}
	device.VerificationURI = "https://evil.example/device"
	if err := printDeviceAuthorization(cmd, base, device); err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("unexpected verification URI returned %v", err)
	}

	output.Reset()
	cmd = &cobra.Command{}
	cmd.SetOut(&output)
	cmd.SetIn(strings.NewReader("654321\n"))
	code, err := readSecondFactor(cmd)
	if err != nil || code != "654321" || !strings.Contains(output.String(), "Authenticator code") {
		t.Fatalf("readSecondFactor = %q, %q, %v", code, output.String(), err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForDevicePoll(canceled, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForDevicePoll cancellation = %v", err)
	}
}

func TestDoMarketplaceJSONDecodesResponseAndError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = io.WriteString(w, `{"value":"decoded"}`)
			return
		}
		http.Error(w, `{"message":"release rejected"}`, http.StatusUnprocessableEntity)
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	var decoded struct {
		Value string `json:"value"`
	}
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/ok", nil)
	if err := doMarketplaceJSON(request, &decoded); err != nil || decoded.Value != "decoded" {
		t.Fatalf("successful JSON response = %#v, %v", decoded, err)
	}
	request, _ = http.NewRequest(http.MethodGet, server.URL+"/bad", nil)
	if err := doMarketplaceJSON(request, nil); err == nil || !strings.Contains(err.Error(), "422 Unprocessable Entity") {
		t.Fatalf("error JSON response = %v", err)
	}
	var token oauthTokenResponse
	request, _ = http.NewRequest(http.MethodGet, server.URL+"/bad", nil)
	if err := doMarketplaceJSON(request, &token); err == nil || token.Error != "" {
		t.Fatalf("error response = %#v, %v", token, err)
	}
	request, _ = http.NewRequest(http.MethodGet, "http://127.0.0.1:1/unreachable", nil)
	if err := doMarketplaceJSON(request, nil); err == nil || !strings.Contains(err.Error(), "contacting marketplace") {
		t.Fatalf("network error = %v", err)
	}
}

func TestMarketplaceDevicePollExpiresWithoutToken(t *testing.T) {
	base, _ := url.Parse("http://localhost")
	// Expired authorization returns before making a network request.
	token, err := pollMarketplaceToken(context.Background(), base, "client", deviceAuthorization{ExpiresIn: -1})
	if token != "" || err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired device flow = %q, %v", token, err)
	}
	if err := copyZipArchive(io.Discard, filepath.Join(t.TempDir(), "missing.zip")); err == nil {
		t.Fatal("copyZipArchive succeeded for a missing archive")
	}
}

func TestPublishPluginCommandCompletesDeviceFlowAndReleaseUpload(t *testing.T) {
	root, pluginDir := committedPluginFixture(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "cmd", "app", "main.go"), "package main\nimport _ \"lemmego.org/app\"\nfunc main() {}\n")
	gitFixture(t, root, "tag", "v1"+".2.3")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/device/code":
			if r.Method != http.MethodPost {
				t.Errorf("device code method = %s", r.Method)
			}
			_ = r.ParseForm()
			if r.Form.Get("scope") != pluginPublishScope || r.Form.Get("client_id") != "test-client" {
				t.Errorf("device code form = %v", r.Form)
			}
			_ = json.NewEncoder(w).Encode(deviceAuthorization{
				DeviceCode: "device", UserCode: "ABCD", VerificationURI: "http://" + r.Host + "/device",
				ExpiresIn: 20, Interval: 1,
			})
		case "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("device_code") != "device" {
				t.Errorf("device token form = %v", r.Form)
			}
			_, _ = io.WriteString(w, `{"access_token":"access"}`)
		case "/api/cli/plugins":
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Errorf("plugin list authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, `{"plugins":[{"id":42,"identity":"billing","slug":"renamed-billing"}]}`)
		case "/api/cli/plugins/42/releases":
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Errorf("release authorization = %q", r.Header.Get("Authorization"))
			}
			if err := r.ParseMultipartForm(2 << 20); err != nil {
				t.Errorf("parse release multipart: %v", err)
			}
			if r.FormValue("version") != "v1.2.3" || r.FormValue("code") != "987654" {
				t.Errorf("release fields = %v", r.Form)
			}
			file, header, err := r.FormFile("source")
			if err != nil {
				t.Errorf("release source missing: %v", err)
			} else {
				defer file.Close()
				if !strings.HasSuffix(header.Filename, ".zip") {
					t.Errorf("release source filename = %q", header.Filename)
				}
				if _, err := io.Copy(io.Discard, file); err != nil {
					t.Errorf("read release source: %v", err)
				}
			}
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = server.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	setPluginPublishFlag(t, "version", "v1"+".2.3")
	setPluginPublishFlag(t, "marketplace", server.URL)
	setPluginPublishFlag(t, "client-id", "test-client")
	var output bytes.Buffer
	pluginPublish.SetOut(&output)
	pluginPublish.SetIn(strings.NewReader("987654\n"))
	pluginPublish.SetContext(context.Background())
	t.Cleanup(func() {
		pluginPublish.SetOut(nil)
		pluginPublish.SetIn(nil)
		pluginPublish.SetContext(nil)
	})
	if err := publishPluginCommand(pluginPublish, []string{pluginDir}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "ABCD") || !strings.Contains(output.String(), "Submitted billing v1.2.3") || !strings.Contains(output.String(), "SHA-256:") {
		t.Fatalf("publish output = %q", output.String())
	}
}

func TestPublishPluginCommandRequiresVersionAndClient(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	setPluginPublishFlag(t, "version", "")
	setPluginPublishFlag(t, "client-id", "")
	if err := publishPluginCommand(pluginPublish, []string{"plugins/missing"}); err == nil || !strings.Contains(err.Error(), "set --version") {
		t.Fatalf("missing version returned %v", err)
	}
	setPluginPublishFlag(t, "version", "invalid")
	if err := publishPluginCommand(pluginPublish, []string{"plugins/missing"}); err == nil || !strings.Contains(err.Error(), "semantic version") {
		t.Fatalf("invalid version returned %v", err)
	}
	setPluginPublishFlag(t, "version", "v1"+".2.3")
	if err := publishPluginCommand(pluginPublish, []string{"plugins/missing"}); err == nil || !strings.Contains(err.Error(), "--client-id") {
		t.Fatalf("missing client ID returned %v", err)
	}
}

func setPluginPublishFlag(t *testing.T, name, value string) {
	t.Helper()
	flag := pluginPublish.Flags().Lookup(name)
	if flag == nil {
		t.Fatalf("plugin publish flag %q does not exist", name)
	}
	previous, err := pluginPublish.Flags().GetString(name)
	if err != nil {
		t.Fatal(err)
	}
	wasChanged := flag.Changed
	t.Cleanup(func() {
		_ = pluginPublish.Flags().Set(name, previous)
		flag.Changed = wasChanged
	})
	if err := pluginPublish.Flags().Set(name, value); err != nil {
		t.Fatal(err)
	}
}
