package oauth2

import (
	"bytes"
	"strings"
	"testing"

	"lemmego.org/app"
)

func TestClientCommandRegistersGrantVariantsAndRejectsInvalidInput(t *testing.T) {
	h := newHarness(t)
	p := &Provider{server: h.server}

	cases := []struct {
		name string
		args []string
		want []string
		omit []string
	}{
		{
			name: "confidential authorization client",
			args: []string{"--name=web", "--redirect-uri=https://app.example.com/cb", "--scopes=read"},
			want: []string{"Client ID:", "Client secret:", "authorization_code, refresh_token"},
		},
		{
			name: "public device client",
			args: []string{"--name=mobile", "--public", "--device", "--scopes=read"},
			want: []string{"Public client:", "device_code, refresh_token"},
			omit: []string{"Client secret:"},
		},
		{
			name: "personal client",
			args: []string{"--name=personal", "--personal", "--scopes=read"},
			want: []string{"Client ID:     " + PersonalAccessClientID, "personal_access"},
		},
		{
			name: "machine client",
			args: []string{"--name=machine", "--client-credentials"},
			want: []string{"client_credentials"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := p.clientCommand(app.Configure())
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.want {
				if !strings.Contains(output.String(), part) {
					t.Errorf("output %q does not contain %q", output.String(), part)
				}
			}
			for _, part := range tc.omit {
				if strings.Contains(output.String(), part) {
					t.Errorf("output %q unexpectedly contains %q", output.String(), part)
				}
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing provider", []string{"--name=web", "--redirect-uri=https://app.example.com/cb"}, "server is not configured"},
		{"missing name", []string{"--redirect-uri=https://app.example.com/cb"}, "--name is required"},
		{"missing redirect", []string{"--name=web"}, "--redirect-uri is required"},
		{"unsafe redirect", []string{"--name=web", "--redirect-uri=javascript:alert(1)"}, "javascript"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := p
			if tc.name == "missing provider" {
				provider = &Provider{}
			}
			cmd := provider.clientCommand(app.Configure())
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Execute() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestOAuthCommandsPurgeRoutesInstallAndKeyGeneration(t *testing.T) {
	h := newHarness(t, func(cfg *Config) { cfg.KeysPath = t.TempDir() })
	p := &Provider{server: h.server}
	t.Chdir(t.TempDir())

	t.Run("purge dry run", func(t *testing.T) {
		cmd := p.purgeCommand(app.Configure())
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetArgs([]string{"--dry-run", "--hours=12"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "Would delete rows") {
			t.Fatalf("purge output = %q", output.String())
		}
	})

	t.Run("routes", func(t *testing.T) {
		cmd := p.routesCommand(app.Configure())
		var output bytes.Buffer
		cmd.SetOut(&output)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"GET  /oauth/authorize", "POST /oauth/token", "Issuer:", "Signing key:"} {
			if !strings.Contains(output.String(), want) {
				t.Errorf("routes output missing %q: %s", want, output.String())
			}
		}
	})

	t.Run("install", func(t *testing.T) {
		key, err := GenerateKey(2048)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteKey(h.server.cfg.KeysPath, key); err != nil {
			t.Fatal(err)
		}
		cmd := p.installCommand(app.Configure())
		var output bytes.Buffer
		cmd.SetOut(&output)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "already exist") || !strings.Contains(output.String(), "publish --tags=") {
			t.Fatalf("install output = %q", output.String())
		}
	})

	t.Run("keys", func(t *testing.T) {
		dir := t.TempDir()
		cmd := p.keysCommand(app.Configure())
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetArgs([]string{"--path", dir, "--length", "2048"})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "Wrote ") || !strings.Contains(output.String(), "kid:") {
			t.Fatalf("keys output = %q", output.String())
		}
		if _, err := NewKeyring(FileKeySource{Dir: dir}); err != nil {
			t.Fatalf("generated keypair cannot be loaded: %v", err)
		}
	})
}
