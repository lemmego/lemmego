package cli

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"
)

func commandWithDevFlags(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	addDevFlags(cmd)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestDevFlagsOverrideTheAppAndTemplProxy(t *testing.T) {
	t.Setenv("APP_HOST", "")
	t.Setenv("APP_PORT", "")

	cmd := commandWithDevFlags(t, "--host", "0.0.0.0", "--port", "8081")
	env, proxy, err := devServerOverrides(cmd)
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"APP_HOST=0.0.0.0", "APP_PORT=8081"}; !reflect.DeepEqual(env, want) {
		t.Fatalf("devServerOverrides environment = %#v, want %#v", env, want)
	}
	if want := "http://localhost:8081"; proxy != want {
		t.Fatalf("templ proxy = %q, want %q", proxy, want)
	}
}

func TestDevFlagsKeepConfiguredDefaultsWhenOmitted(t *testing.T) {
	t.Setenv("APP_HOST", "")
	t.Setenv("APP_PORT", "")

	env, proxy, err := devServerOverrides(commandWithDevFlags(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 0 {
		t.Fatalf("devServerOverrides environment = %#v, want no overrides", env)
	}
	if want := "http://localhost:1490"; proxy != want {
		t.Fatalf("templ proxy = %q, want %q", proxy, want)
	}
}

func TestDevHostFlagSupportsIPv6Proxy(t *testing.T) {
	t.Setenv("APP_HOST", "")
	t.Setenv("APP_PORT", "")

	env, proxy, err := devServerOverrides(commandWithDevFlags(t, "--host", "::1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"APP_HOST=::1"}; !reflect.DeepEqual(env, want) {
		t.Fatalf("devServerOverrides environment = %#v, want %#v", env, want)
	}
	if want := "http://[::1]:1490"; proxy != want {
		t.Fatalf("templ proxy = %q, want %q", proxy, want)
	}
}

func TestDevPortFlagRejectsPortsOutsideTCPRange(t *testing.T) {
	for _, value := range []string{"0", "65536", "-1"} {
		t.Run(value, func(t *testing.T) {
			_, _, err := devServerOverrides(commandWithDevFlags(t, "--port="+value))
			if err == nil {
				t.Fatalf("port %s was accepted", value)
			}
		})
	}
}

func TestDevHostFlagRejectsAnEmptyValue(t *testing.T) {
	_, _, err := devServerOverrides(commandWithDevFlags(t, "--host="))
	if err == nil {
		t.Fatal("an explicitly empty host was accepted")
	}
}
