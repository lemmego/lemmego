package orm_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTheORMsTestsDoNotLinkTheFramework.
//
// The ORM stands alone, and so does its test binary, because the binary is
// where the read and write benchmarks that gate the ORM's performance run.
// With lemmego.org/app linked, every garbage collection in it costs more:
// on SQLite BenchmarkReadFind read 4-5% slower, and BenchmarkReadRaw and
// BenchmarkWriteExecRaw 2-3% slower, than the same ORM measured without it,
// which is the framework's cost and not the ORM's. A test that needs a request's *app.Ctx belongs in
// lemmego.org/connectors/orm, which links both.
func TestTheORMsTestsDoNotLinkTheFramework(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-test", ".").Output()
	if err != nil {
		t.Fatalf("listing dependencies: %v", err)
	}
	for _, dep := range strings.Fields(string(out)) {
		if dep == "lemmego.org/app" || strings.HasPrefix(dep, "lemmego.org/app/") {
			t.Errorf("the ORM's tests link %s. Move the test that needs it to "+
				"lemmego.org/connectors/orm; lemmego.org/ctxkey declares the "+
				"context key without the framework.", dep)
		}
	}
}
