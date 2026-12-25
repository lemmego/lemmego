package cli

import (
	"strings"
	"testing"
)

// A scaffolded login answers an email nobody has exactly as it answers a
// wrong password. It answered 404 (500 before v0.5.0) for one and 422 with
// the reason for the other, which told anyone which emails had accounts.
func TestScaffoldedLoginAttemptsAndRemembers(t *testing.T) {
	for _, cfg := range authCombinations() {
		if !cfg.EnableAuth || cfg.SQLDriver == SQLNone {
			continue
		}
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			api := readGenerated(t, root, "internal/routes/api.go")
			for _, want := range []string{"auth.Attempt(c, input.Email, input.Password, auth.Remember(input.Remember))", "auth.Token(c)"} {
				if !strings.Contains(api, want) {
					t.Errorf("internal/routes/api.go lacks %q", want)
				}
			}
			if strings.Contains(api, "auth.Login(") || strings.Contains(api, "FindByEmail") || strings.Contains(api, "ForLogin") {
				t.Error("the login still looks the user up itself rather than through auth.Attempt")
			}
			if !strings.Contains(readGenerated(t, root, "internal/inputs/login_input.go"), "Remember bool") {
				t.Error("the login input has no Remember field for a remember-me checkbox")
			}
			if !strings.Contains(readGenerated(t, root, "internal/routes/routes_test.go"), "func TestRememberMeSurvivesABrowserRestart(") {
				t.Error("the generated route tests do not check remember-me")
			}
			migration := readGenerated(t, root, "internal/migrations/20250903034030_create_remember_tokens_table.go")
			if !strings.Contains(migration, "migration.SQLFor(auth.RememberTokensTable)") {
				t.Error("the remember_tokens migration does not take its DDL from auth")
			}
			if !strings.Contains(readGenerated(t, root, "internal/routes/routes_test.go"), "func TestALoginDoesNotSayWhichEmailsHaveAccounts(") {
				t.Error("the generated route tests do not check the login")
			}
		})
	}
}
