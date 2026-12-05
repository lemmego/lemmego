package app

import "testing"

type testSvc struct{ val string }

type testServiceContract interface {
	Value() string
}

type testServiceImplementation struct{ value string }

func (s *testServiceImplementation) Value() string { return s.value }

func registerTestService[T any](t *testing.T, a AppEngine, service T) {
	t.Helper()
	a.WithProviders([]Provider{ProviderFunc(func(p *ProviderContext) error {
		return p.Register[T](service)
	})})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
}
