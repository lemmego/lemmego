package app

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrAppClosed = errors.New("application is shut down")

// Boot starts the configured providers once, in declaration order.
func (a *application) Boot() error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	return a.bootLocked()
}

func (a *application) bootLocked() error {
	if a.bootErr != nil {
		return a.bootErr
	}
	if a.closed {
		return ErrAppClosed
	}
	if a.bootAttempted {
		return nil
	}
	a.bootAttempted = true
	// Printed however the boot ends, failure included: the trace is set by
	// the configure phase below, so it is read when the boot returns.
	defer func() {
		if a.trace != nil {
			a.trace.print(a.traceOut)
		}
	}()
	// The configure phase first: every configuration resolved and checked,
	// and the whole list of problems returned, before any provider opens or
	// dials anything.
	if err := a.configure(); err != nil {
		a.bootErr = err
		return err
	}
	a.Dispatch(ServicesRegistering)
	if err := a.registerProviders(); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		a.bootErr = errors.Join(err, a.shutdownLocked(ctx))
		return a.bootErr
	}
	a.Dispatch(ServicesRegistered)
	return nil
}

func (a *application) provide(provider Provider, label string) error {
	registration := &providerRegistration{registry: a.serviceRegistry, provider: label, open: true}
	defer func() {
		registration.registry.mu.Lock()
		registration.open = false
		registration.registry.mu.Unlock()
	}()
	return provider.Provide(&ProviderContext{App: a, registration: registration})
}

// Shutdown releases resources owned by this application. Servers using
// Handler directly should stop accepting and drain requests before calling it.
func (a *application) Shutdown(ctx context.Context) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	return a.shutdownLocked(ctx)
}

func (a *application) shutdownLocked(ctx context.Context) error {
	if a.closed {
		return a.shutdownErr
	}
	a.closed = true
	a.shuttingDown.Store(true)

	var errs []error
	if err := a.eventRegistry.Shutdown(ctx); err != nil {
		errs = append(errs, fmt.Errorf("shut down event registry: %w", err))
	}
	for i := len(a.startedProviders) - 1; i >= 0; i-- {
		if provider, ok := a.startedProviders[i].(ShutdownProvider); ok {
			if err := stopProvider(ctx, provider); err != nil {
				errs = append(errs, fmt.Errorf("shut down provider %d (%T): %w", i+1, provider, err))
			}
		}
	}
	a.startedProviders = nil
	a.serviceRegistry.clear()
	a.handler = nil
	a.shutdownErr = errors.Join(errs...)
	return a.shutdownErr
}

func stopProvider(ctx context.Context, provider ShutdownProvider) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("cleanup panicked (%T)", recovered)
		}
	}()
	return provider.Shutdown(ctx)
}
