package app

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
)

var (
	ErrInvalidService     = errors.New("invalid service registration")
	ErrDuplicateService   = errors.New("service already registered")
	ErrRegistrationClosed = errors.New("service registration is closed")
)

type registeredService struct {
	value    any
	provider string
}

// ServiceRegistry stores the finished services of one application.
type ServiceRegistry struct {
	mu       sync.RWMutex
	services map[reflect.Type]registeredService
}

func newServiceRegistry() *ServiceRegistry {
	return &ServiceRegistry{services: make(map[reflect.Type]registeredService)}
}

// ServiceView gives consumers typed read access to the application's services.
// Its zero value represents an empty registry.
type ServiceView struct {
	registry *ServiceRegistry
}

// Lookup retrieves the service registered under exactly T.
func (s ServiceView) Lookup[T any]() (T, bool) {
	var zero T
	if s.registry == nil {
		return zero, false
	}
	s.registry.mu.RLock()
	defer s.registry.mu.RUnlock()
	entry, ok := s.registry.services[reflect.TypeFor[T]()]
	if !ok {
		return zero, false
	}
	value, ok := entry.value.(T)
	return value, ok
}

// Require retrieves the service or reports the exact missing type.
func (s ServiceView) Require[T any]() (T, error) {
	value, ok := s.Lookup[T]()
	if !ok {
		return value, fmt.Errorf("%w: %v", ErrServiceNotFound, reflect.TypeFor[T]())
	}
	return value, nil
}

// MustGet retrieves a required service or panics with the lookup error.
func (s ServiceView) MustGet[T any]() T {
	value, err := s.Require[T]()
	if err != nil {
		panic(err)
	}
	return value
}

// Get retrieves a required service or panics with the lookup error. It is
// MustGet under the name app.Get uses, so a handler holding a Context reads
// c.Services().Get[*orm.DB]() rather than app.Get[*orm.DB](c.App()).
//
// App and Context cannot carry this method themselves: they are interfaces,
// and an interface method cannot have type parameters.
func (s ServiceView) Get[T any]() T { return s.MustGet[T]() }

// GetTyped is the package form of ServiceView.Lookup.
func GetTyped[T any](s ServiceView) (T, bool) {
	return s.Lookup[T]()
}

func (r *ServiceRegistry) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.services)
}

func (p *ProviderContext) register(key reflect.Type, value any, fallback bool) (bool, error) {
	if p == nil || p.registration == nil {
		return false, fmt.Errorf("%w: %v", ErrRegistrationClosed, key)
	}
	registration := p.registration
	registration.registry.mu.Lock()
	defer registration.registry.mu.Unlock()
	if !registration.open {
		return false, fmt.Errorf("%s: %w for %v", registration.provider, ErrRegistrationClosed, key)
	}
	if isNilService(value) {
		return false, fmt.Errorf("%s: %w: nil value for %v", registration.provider, ErrInvalidService, key)
	}
	if previous, ok := registration.registry.services[key]; ok {
		if fallback {
			return false, nil
		}
		return false, fmt.Errorf("%s: %w: %v (registered by %s)", registration.provider, ErrDuplicateService, key, previous.provider)
	}
	registration.registry.services[key] = registeredService{value: value, provider: registration.provider}
	return true, nil
}

func isNilService(value any) bool {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return v.IsZero()
	default:
		return false
	}
}
