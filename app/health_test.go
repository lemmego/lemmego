package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewHealthCheckerInitializesDefaults(t *testing.T) {
	h := NewHealthChecker(nil)
	h.RegisterCheck("ok", HealthCheck{CheckFunc: func(context.Context) error { return nil }})
	status := h.Check(nil)
	if status.Status != "healthy" {
		t.Fatalf("status = %q, want healthy", status.Status)
	}
}

func TestZeroValueHealthCheckerIsUsable(t *testing.T) {
	var h HealthChecker
	h.RegisterCheck("missing", HealthCheck{})
	status := h.Check(context.Background())
	if status.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", status.Status)
	}
}

// TestTheHealthCheckerIsOneObject is the regression for a subsystem that was
// inert.
//
// GetHealthChecker built a new HealthChecker on every call, so a provider
// registering a check wrote into a throwaway and the HTTP handler served a
// different, empty one. /health answered "healthy" having checked nothing,
// which is worse than not having the endpoint — it is a monitoring signal
// that cannot fail.
func TestTheHealthCheckerIsOneObject(t *testing.T) {
	application := &application{serviceRegistry: newServiceRegistry()}

	first := application.HealthChecker()
	second := application.HealthChecker()
	if first != second {
		t.Fatal("HealthChecker returned two different checkers, so a registered check is invisible to the handler")
	}
	// The deprecated name is the same checker, not a second one.
	if application.GetHealthChecker() != first {
		t.Fatal("GetHealthChecker returned a different checker from HealthChecker")
	}

	// A check registered through one accessor is run by another.
	application.HealthChecker().RegisterCheck("canary", HealthCheck{
		Name:      "canary",
		Critical:  true,
		CheckFunc: func(context.Context) error { return errors.New("down") },
	})

	status := application.HealthChecker().Check(context.Background())
	if _, ok := status.Checks["canary"]; !ok {
		t.Fatalf("the registered check was not run: %+v", status.Checks)
	}
	if status.Status != "unhealthy" {
		t.Errorf("status = %q, want unhealthy", status.Status)
	}
}

// TestHealthCheckerIsOnTheInterface: it was only on the concrete type, so
// no provider and no route callback — which both receive App — could reach
// the health subsystem at all. The deprecated GetHealthChecker stays on App
// for v0.6.0, so code calling it compiles unchanged.
func TestHealthCheckerIsOnTheInterface(t *testing.T) {
	var reachable interface {
		HealthChecker() *HealthChecker
	} = &application{serviceRegistry: newServiceRegistry()}

	if reachable.HealthChecker() == nil {
		t.Fatal("no checker")
	}

	// And through App itself, which is what a provider is handed.
	var _ interface {
		HealthChecker() *HealthChecker
		GetHealthChecker() *HealthChecker
	} = App(nil)
}

// TestCheckSurvivesAnApplicationWithNoConfiguration.
//
// Check reads app.name and app.env for the response envelope. Config()
// returns an interface, so an application built without one returns a nil
// interface and Get panicked — inside Check, which is outside the protection
// runCheck gives a failing check, so the panic reached the HTTP handler. A
// monitoring endpoint that can take the process down is a worse liability
// than no monitoring endpoint.
func TestCheckSurvivesAnApplicationWithNoConfiguration(t *testing.T) {
	application := &application{serviceRegistry: newServiceRegistry()}
	checker := application.HealthChecker()
	checker.RegisterCheck("ok", HealthCheck{
		Name:      "ok",
		CheckFunc: func(context.Context) error { return nil },
	})

	status := checker.Check(context.Background())
	if status == nil || status.Status != "healthy" {
		t.Fatalf("status = %+v", status)
	}
}

func TestHealthEndpointValidatesTimeoutAndMapsHealthToHTTP(t *testing.T) {
	h := NewHealthChecker(nil)
	h.RegisterCheck("optional", HealthCheck{CheckFunc: func(context.Context) error { return errors.New("cache offline") }})
	handler := h.HealthCheckHandler()

	bad := httptest.NewRecorder()
	handler.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/health?timeout=soon", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid timeout status = %d", bad.Code)
	}

	degraded := httptest.NewRecorder()
	handler.ServeHTTP(degraded, httptest.NewRequest(http.MethodGet, "/health?timeout=1s", nil))
	if degraded.Code != http.StatusOK || degraded.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("degraded response = %d %q", degraded.Code, degraded.Body.String())
	}

	h.InvalidateCache()
	h.RegisterCheck("database", HealthCheck{Critical: true, CheckFunc: func(context.Context) error { return errors.New("database offline") }})
	unhealthy := httptest.NewRecorder()
	handler.ServeHTTP(unhealthy, httptest.NewRequest(http.MethodGet, "/health", nil))
	if unhealthy.Code != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy response status = %d", unhealthy.Code)
	}
}

func TestHealthLivenessReadinessAndCacheInvalidation(t *testing.T) {
	h := NewHealthChecker(nil)
	live := httptest.NewRecorder()
	h.LivenessHandler().ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/live", nil))
	if live.Code != http.StatusOK || live.Body.String() != `{"status":"ok"}` {
		t.Fatalf("liveness = %d %q", live.Code, live.Body.String())
	}

	ready := httptest.NewRecorder()
	h.ReadinessHandler().ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if ready.Code != http.StatusOK || ready.Body.String() != `{"status":"ready"}` {
		t.Fatalf("readiness = %d %q", ready.Code, ready.Body.String())
	}

	h.SetCacheDuration(-1)
	h.InvalidateCache()
	h.RegisterCheck("database", HealthCheck{Critical: true, CheckFunc: func(context.Context) error { return errors.New("down") }})
	notReady := httptest.NewRecorder()
	h.ReadinessHandler().ServeHTTP(notReady, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if notReady.Code != http.StatusServiceUnavailable || notReady.Body.String() != `{"status":"not_ready"}` {
		t.Fatalf("unready = %d %q", notReady.Code, notReady.Body.String())
	}

	h.SetCacheDuration(0)
	h.Check(context.Background())
	if h.cachedStatus == nil {
		t.Fatal("Check did not cache its result")
	}
	h.InvalidateCache()
	if h.cachedStatus != nil {
		t.Fatal("InvalidateCache left the cached result in place")
	}
	h.UnregisterCheck("database")
	h.UnregisterCheck("missing")
}

func TestRegisterDefaultHealthChecksReportMissingServices(t *testing.T) {
	h := NewHealthChecker(nil)
	h.RegisterDefaultChecks()
	status := h.Check(context.Background())
	if status.Status != "unhealthy" || len(status.Checks) != 2 {
		t.Fatalf("default checks status = %+v", status)
	}
	if status.Checks["filesystem"].Status != "fail" || status.Checks["session"].Status != "fail" {
		t.Fatalf("default checks without providers = %+v", status.Checks)
	}
}

// The envelope names the application and its environment from the typed
// configuration the configure phase resolved: APP_NAME and APP_ENV.
func TestCheckReportsTheResolvedNameAndEnvironment(t *testing.T) {
	a := Configure(WithEnv(map[string]string{"APP_NAME": "acme", "APP_ENV": "staging"}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	status := a.HealthChecker().Check(context.Background())
	if status.Version != "acme" || status.Env != "staging" {
		t.Errorf("envelope = version %q env %q, want acme and staging", status.Version, status.Env)
	}
}
