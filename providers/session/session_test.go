package session

import (
	"net"
	"strconv"
	"testing"
	"time"

	"lemmego.org/app"
)

// The redis driver dials the shared REDIS_* connection.
func TestProviderUsesApplicationConfigForRedis(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	accepted := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			close(accepted)
			conn.Close()
		}
	}()

	port := listener.Addr().(*net.TCPAddr).Port
	a := app.Configure(app.WithEnv(map[string]string{
		"SESSION_DRIVER": "redis",
		"REDIS_URL":      "",
		"REDIS_HOST":     "127.0.0.1",
		"REDIS_PORT":     strconv.Itoa(port),
	}))
	a.WithProviders([]app.Provider{(&Provider{})})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}

	_, _, _ = Get(a).Store.Find("test")
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatalf("Redis provider did not use application-configured port %s", strconv.Itoa(port))
	}
}
