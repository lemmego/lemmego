package tasker_test

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/ai"
	aitasker "lemmego.org/ai/tasker"
)

type fakeProvider struct{}

func (fakeProvider) Generate(context.Context, ai.Request) (ai.Response, error) {
	return ai.Response{}, nil
}
func (fakeProvider) Stream(context.Context, ai.Request, func(string) error) (ai.Response, error) {
	return ai.Response{}, nil
}

func TestRuntimeMiddlewareMakesRuntimeAvailableToQueuedJob(t *testing.T) {
	client, err := ai.NewClient("test", map[string]ai.Provider{"test": fakeProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	middleware := aitasker.RuntimeMiddleware(runtime)
	err = middleware(context.Background(), nil, nil, func(ctx context.Context) error {
		got, ok := aitasker.RuntimeFromContext(ctx)
		if !ok || got != runtime {
			t.Fatalf("RuntimeFromContext() = %p, %v, want %p", got, ok, runtime)
		}
		called = true
		return nil
	})
	if err != nil || !called {
		t.Fatalf("middleware err=%v called=%v", err, called)
	}
}

func TestRuntimeMiddlewareRejectsMissingRuntime(t *testing.T) {
	if middleware := aitasker.RuntimeMiddleware(nil); middleware != nil {
		t.Fatal("RuntimeMiddleware(nil) should be nil")
	}
	if runtime, ok := aitasker.RuntimeFromContext(context.Background()); ok || runtime != nil {
		t.Fatalf("RuntimeFromContext() = %v, %v", runtime, ok)
	}
}

func TestRuntimeMiddlewareRepairsNilContextAndPropagatesErrors(t *testing.T) {
	client, err := ai.NewClient("test", map[string]ai.Provider{"test": fakeProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := ai.NewRuntime(client)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("job failed")
	err = aitasker.RuntimeMiddleware(runtime)(nil, nil, nil, func(ctx context.Context) error {
		if ctx == nil {
			t.Fatal("middleware passed a nil context")
		}
		if got, ok := aitasker.RuntimeFromContext(ctx); !ok || got != runtime {
			t.Fatalf("RuntimeFromContext() = %p, %v", got, ok)
		}
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("middleware error = %v, want %v", err, want)
	}
}
