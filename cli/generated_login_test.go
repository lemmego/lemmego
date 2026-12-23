package cli

import (
	"strings"
	"testing"
)

// A scaffolded login answers an email nobody has exactly as it answers a
// wrong password. It answered 404 (500 before v0.5.0) for one and 422 with
// the reason for the other, which told anyone which emails had accounts.
func TestScaffoldedLoginAnswersEveryFailureAlike(t *testing.T) {
	for _, cfg := range authCombinations() {
		if !cfg.EnableAuth || cfg.SQLDriver == SQLNone {
			continue
		}
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			api := readGenerated(t, root, "internal/routes/api.go")
			for _, want := range []string{"ForLogin(c.RequestContext(), input.Email)", "auth.Login(c, account,", "c.Error(http.StatusUnprocessableEntity, errInvalidCredentials)"} {
				if !strings.Contains(api, want) {
					t.Errorf("internal/routes/api.go lacks %q", want)
				}
			}
			if strings.Contains(api, "result.Err)") || strings.Contains(api, "FindByEmail") {
				t.Error("the login still answers with the reason it failed, or looks the user up in a way that fails differently for a missing one")
			}
			if !strings.Contains(readGenerated(t, root, "internal/repos/user_repo.go"), "func (r *UserRepository) ForLogin(") {
				t.Error("the user repository has no ForLogin")
			}
			if !strings.Contains(readGenerated(t, root, "internal/routes/routes_test.go"), "func TestALoginDoesNotSayWhichEmailsHaveAccounts(") {
				t.Error("the generated route tests do not check the login")
			}
		})
	}
}
