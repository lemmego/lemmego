package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A generated project binds and validates its input with c.Validate[T](),
// the short form the docs and the conventions skill teach, rather than the
// c.Inputs().Validate[T]() it is short for. A project generated with one
// idiom and documented with the other is a project whose readers wonder which
// one is right.
func TestGeneratedProjectsBindInputWithValidate(t *testing.T) {
	want := map[string]bool{
		"c.Validate[inputs.RegisterInput]()":      false,
		"c.Validate[inputs.LoginInput]()":         false,
		"c.Validate[inputs.SendWelcomeInput]()":   false,
		"c.Validate[inputs.StartCheckoutInput]()": false,
	}
	for _, cfg := range authCombinations() {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || filepath.Ext(path) != ".go" {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				text := string(data)
				if strings.Contains(text, "Inputs().Validate[") {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s uses c.Inputs().Validate[T](); generate c.Validate[T]()", rel)
				}
				for call := range want {
					if strings.Contains(text, call) {
						want[call] = true
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	for call, seen := range want {
		if !seen {
			t.Errorf("no generated project calls %s", call)
		}
	}
}
