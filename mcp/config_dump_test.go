package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/fsys"
)

// redactionSettings stands for an application's own settings: every way a
// secret can sit in a resolved configuration.
type redactionSettings struct {
	StripePassword string            // by field name
	Passphrase     string            `secret:"true"` // by tag, on a name that says nothing
	Upload         fsys.Disk         // by map key: Settings["secret"]
	Webhooks       map[string]string // by map key, in the application's own map
	DatabaseURL    string            // a credential inside a URL
	Tokens         []string          // a list under a secret name
	Pool           any               // a handle, not configuration
	EmptyToken     string            // an unset secret stays visibly unset
	Timeout        time.Duration
	Region         string
}

var secrets = []string{"pw-by-name", "pw-by-tag", "s3-secret-value", "hook-signing-secret", "url-password", "token-one"}

func redactionServer(t *testing.T) *Server {
	t.Helper()
	a := app.Configure(app.WithSettings(func(*config.Env) redactionSettings {
		return redactionSettings{
			StripePassword: "pw-by-name",
			Passphrase:     "pw-by-tag",
			Upload: fsys.Disk{Driver: "s3", Settings: fsys.Settings{
				"bucket": "uploads", "key": "AKIAEXAMPLE", "secret": "s3-secret-value",
			}},
			Webhooks:    map[string]string{"signing_secret": "hook-signing-secret", "url": "https://hooks.test"},
			DatabaseURL: "postgres://app:url-password@db.internal:5432/app",
			Tokens:      []string{"token-one"},
			Pool:        &sql.DB{},
			Timeout:     90 * time.Second,
			Region:      "eu-west-1",
		}
	}))
	return New(a)
}

// The config tool never prints a secret, in its text or in its structured
// output, whether the secret is marked by its field's name, by a
// `secret:"true"` tag, or by its key in a map such as a disk's Settings —
// and what is not secret stays readable.
func TestTheConfigToolNeverPrintsASecret(t *testing.T) {
	server := redactionServer(t)
	result, out, err := server.config(context.Background(), nil, configInput{})
	if err != nil {
		t.Fatal(err)
	}
	structured, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(toolText(result), secret) {
			t.Errorf("the text prints %q", secret)
		}
		if strings.Contains(string(structured), secret) {
			t.Errorf("the structured output carries %q", secret)
		}
	}

	settings := out.Value.(map[string]any)["mcp.redactionSettings"].(map[string]any)
	disk := settings["Upload"].(map[string]any)["Settings"].(map[string]any)
	for name, got := range map[string]any{
		"StripePassword":    settings["StripePassword"],
		"Passphrase":        settings["Passphrase"],
		"Settings[secret]":  disk["secret"],
		"Webhooks[signing]": settings["Webhooks"].(map[string]any)["signing_secret"],
		"Tokens":            settings["Tokens"],
		"Settings[key]":     disk["key"],
	} {
		if got != Redacted {
			t.Errorf("%s = %#v, want it withheld", name, got)
		}
	}
	for name, check := range map[string]bool{
		"the bucket":           disk["bucket"] == "uploads",
		"the region":           settings["Region"] == "eu-west-1",
		"the timeout":          settings["Timeout"] == "1m30s",
		"the URL's host":       strings.Contains(settings["DatabaseURL"].(string), "db.internal"),
		"an empty token":       settings["EmptyToken"] == "",
		"the handle's type":    settings["Pool"] == "<*sql.DB>",
		"a non-secret map key": settings["Webhooks"].(map[string]any)["url"] == "https://hooks.test",
	} {
		if !check {
			t.Errorf("%s is not readable: %#v", name, settings)
		}
	}

	// One value at a time is withheld the same way.
	for _, key := range []string{"mcp.redactionSettings.Upload.Settings.secret", "mcp.redactionSettings.Passphrase", "mcp.redactionSettings"} {
		result, single, err := server.config(context.Background(), nil, configInput{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(single)
		for _, secret := range secrets {
			if strings.Contains(toolText(result), secret) || strings.Contains(string(encoded), secret) {
				t.Errorf("%s prints %q", key, secret)
			}
		}
	}
}
