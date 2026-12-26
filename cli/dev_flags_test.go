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

// The dev proxy listens where the application would have: the configured or
// given host (every interface when there is none) and port.
func TestDevProxyListensWhereTheApplicationWould(t *testing.T) {
	for _, tc := range []struct {
		host string
		args []string
		want string
	}{
		{"", nil, ":1490"},
		{"127.0.0.1", nil, "127.0.0.1:1490"},
		{"", []string{"--host", "::1", "--port", "8081"}, "[::1]:8081"},
		{"0.0.0.0", []string{"--port", "8081"}, "0.0.0.0:8081"},
	} {
		t.Setenv("APP_HOST", tc.host)
		t.Setenv("APP_PORT", "")
		cmd := commandWithDevFlags(t, tc.args...)
		_, url, err := devServerOverrides(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if got := devListenAddress(cmd, url); got != tc.want {
			t.Errorf("APP_HOST=%q %v: the proxy listens on %q, want %q", tc.host, tc.args, got, tc.want)
		}
	}
	if proxy, _ := commandWithDevFlags(t).Flags().GetBool("proxy"); !proxy {
		t.Error("the proxy is off unless asked for")
	}
}
