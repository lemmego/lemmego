package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gen auth-adapter reads the model's key type from its source and writes the
// matching parse and format; it refuses a model it cannot serve rather than
// writing an adapter that does not compile.
func TestAuthAdapterReadsTheModelsKey(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("member.go", "package models\n\ntype Member struct {\n\tID string\n\tPasswordHash string\n}\n")
	write("user.go", "package models\n\ntype User struct {\n\tID int32\n\tPassword string\n}\n")
	write("broken.go", "package models\n\ntype Keyless struct {\n\tPassword string\n}\n")

	member, err := describeAuthModel(dir, "Member", "PasswordHash")
	if err != nil || member.keyKind != "string" {
		t.Fatalf("Member = %+v, %v; want a string key", member, err)
	}
	user, err := describeAuthModel(dir, "User", "Password")
	if err != nil || user.keyKind != "int" || user.keyBits != 32 {
		t.Fatalf("User = %+v, %v; want a 32-bit int key", user, err)
	}
	for model, want := range map[string]string{"Keyless": "no ID field", "Member": "no Password field", "Missing": "no struct named Missing"} {
		if _, err := describeAuthModel(dir, model, "Password"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", model, err, want)
		}
	}

	for _, orm := range []string{"gorm", "bun"} {
		user.orm, user.packageName, user.modelImport, user.modelPackage, user.login = orm, "repos", "example.com/app/internal/models", "models", "email"
		source, err := user.render()
		if err != nil {
			t.Fatalf("%s: %v", orm, err)
		}
		for _, want := range []string{"strconv.ParseInt(id, 10, 32)", "strconv.FormatInt(int64(user.ID), 10)", `"email = ?"`, "func (AuthUsers) ByLogin("} {
			if !strings.Contains(string(source), want) {
				t.Errorf("%s adapter lacks %q:\n%s", orm, want, source)
			}
		}
	}
	if _, err := (authAdapter{orm: "orm"}).render(); err == nil || !strings.Contains(err.Error(), "ormauth") {
		t.Errorf("--orm orm = %v; want it pointed at ormauth", err)
	}
}
