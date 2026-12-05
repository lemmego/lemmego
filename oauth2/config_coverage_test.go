package oauth2

import (
	"strings"
	"testing"
	"time"

	"lemmego.org/config"
)

func TestResolveConfigLayersDefaultsAndPublishedValues(t *testing.T) {
	defaults, err := resolveConfig(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.RoutePrefix != "/oauth" || defaults.KeyLength != 2048 || defaults.AccessTokenTTL != time.Hour || !defaults.RequirePKCE {
		t.Fatalf("defaults = %#v", defaults)
	}

	explicit := &Config{Issuer: "https://issuer.example", RoutePrefix: "/tokens/", Scopes: map[string]string{"read": "Read"}}
	resolved, err := resolveConfig(explicit, config.M{
		"audience":                     "https://api.example",
		"login_route":                  "/sign-in",
		"require_pkce":                 false,
		"refresh_rotation":             false,
		"skip_consent_for_first_party": false,
		"management_routes":            false,
		"prune_after_hours":            24,
		"keys":                         config.M{"path": "/secure/keys", "length": 3072},
		"ttl": config.M{
			"access_token": "30m", "refresh_token": 2 * time.Hour,
			"auth_code": "45s", "device_code": "12m", "personal_token": "2160h",
		},
		"reuse_grace_period": "3m",
		"revocation":         " CACHED ",
		"scopes":             config.M{"write": "Write", "ignored": 7},
		"cors_origins":       "https://one.example, , https://two.example ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.RoutePrefix != "/tokens" || resolved.Audience != "https://api.example" || resolved.LoginRoute != "/sign-in" {
		t.Fatalf("resolved routes = %#v", resolved)
	}
	if resolved.RequirePKCE || resolved.RefreshRotation || resolved.SkipConsentForFirstParty || resolved.ManagementRoutes {
		t.Fatalf("boolean overrides were ignored: %#v", resolved)
	}
	if resolved.KeyLength != 3072 || resolved.KeysPath != "/secure/keys" || resolved.AccessTokenTTL != 30*time.Minute || resolved.RefreshTokenTTL != 2*time.Hour || resolved.AuthCodeTTL != 45*time.Second || resolved.DeviceCodeTTL != 12*time.Minute || resolved.PersonalTokenTTL != 90*24*time.Hour {
		t.Fatalf("key or duration overrides = %#v", resolved)
	}
	if resolved.ReuseGracePeriod != 3*time.Minute || resolved.Revocation != RevocationCached || resolved.PruneAfterHours != 24 {
		t.Fatalf("policy overrides = %#v", resolved)
	}
	if resolved.Scopes["read"] != "Read" || resolved.Scopes["write"] != "Write" || resolved.Scopes["ignored"] != "" {
		t.Fatalf("scopes = %#v", resolved.Scopes)
	}
	if strings.Join(resolved.CORSOrigins, "|") != "https://one.example|https://two.example" {
		t.Fatalf("CORS origins = %#v", resolved.CORSOrigins)
	}
}

func TestResolveConfigReturnsHelpfulErrorsForInvalidValues(t *testing.T) {
	cases := []struct {
		name    string
		section config.M
		want    string
	}{
		{"duration", config.M{"ttl": config.M{"access_token": "soon"}}, "not a duration"},
		{"unit", config.M{"ttl": config.M{"access_token": 30}}, "has no unit"},
		{"revocation", config.M{"revocation": "sometimes"}, "revocation"},
		{"route", config.M{"route_prefix": "oauth"}, "must start with /"},
		{"root route", config.M{"route_prefix": "/"}, "must not be /"},
		{"key size", config.M{"keys": config.M{"length": 1024}}, "below 2048"},
		{"prefix", config.M{"table_prefix": "oauth;drop"}, "letters, digits and underscores"},
		{"access ttl", config.M{"ttl": config.M{"access_token": "0s"}}, "must be positive"},
		{"auth code ttl", config.M{"ttl": config.M{"auth_code": "-1s"}}, "must be positive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveConfig(nil, tc.section)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestApplyDefaultsFillsZeroConfigurationFields(t *testing.T) {
	cfg := &Config{Issuer: "https://issuer.example", KeyLength: 4096, AccessTokenTTL: 2 * time.Hour}
	applyDefaultsTo(cfg)
	if cfg.RoutePrefix != "/oauth" || cfg.KeysPath != "./storage/oauth" || cfg.KeyLength != 4096 || cfg.AccessTokenTTL != 2*time.Hour {
		t.Fatalf("defaults did not preserve explicit values: %#v", cfg)
	}
	if cfg.RefreshTokenTTL != 14*24*time.Hour || cfg.AuthCodeTTL != time.Minute || cfg.DeviceCodeTTL != 10*time.Minute || cfg.PersonalTokenTTL != 365*24*time.Hour || cfg.Revocation != RevocationAlways || cfg.LoginRoute != "/login" || cfg.TablePrefix != "oauth_" || cfg.DeviceInterval != 5 || cfg.PruneAfterHours != 168 || cfg.Scopes == nil {
		t.Fatalf("missing zero-value defaults: %#v", cfg)
	}
}

func TestApplyDurationSupportsDurationStringsAndRejectsAmbiguousValues(t *testing.T) {
	var got time.Duration
	if err := applyDuration(config.M{"value": time.Minute}, "value", &got); err != nil || got != time.Minute {
		t.Fatalf("duration value = %s, err = %v", got, err)
	}
	if err := applyDuration(config.M{"value": " 2h "}, "value", &got); err != nil || got != 2*time.Hour {
		t.Fatalf("duration string = %s, err = %v", got, err)
	}
	if err := applyDuration(config.M{"value": "  "}, "value", &got); err != nil || got != 2*time.Hour {
		t.Fatalf("blank duration changed value to %s, err = %v", got, err)
	}
	if err := applyDuration(config.M{"value": 60}, "value", &got); err == nil {
		t.Fatal("ambiguous integer duration was accepted")
	}
	if err := applyDuration(config.M{"value": "not-a-duration"}, "value", &got); err == nil {
		t.Fatal("malformed duration was accepted")
	}
}

func TestConfigURLBuildersUseIssuerAndResolvedRoutePrefix(t *testing.T) {
	cfg := &Config{Issuer: "https://issuer.example/", RoutePrefix: "/oauth"}
	if got := cfg.URL("/authorize"); got != "https://issuer.example/oauth/authorize" {
		t.Fatalf("URL = %q", got)
	}
	if got := cfg.RootURL("/.well-known/oauth-authorization-server"); got != "https://issuer.example/.well-known/oauth-authorization-server" {
		t.Fatalf("RootURL = %q", got)
	}
}
