package orm

import (
	"errors"
	"fmt"
	"testing"
)

// ErrNotFound says what it is to a package that cannot import this one: the
// HTTP layer answers an error reporting NotFound() with 404.
func TestErrNotFoundReportsNotFound(t *testing.T) {
	var missing interface{ NotFound() bool }
	wrapped := fmt.Errorf("loading: %w", ErrNotFound)
	if !errors.As(wrapped, &missing) || !missing.NotFound() {
		t.Fatal("a wrapped ErrNotFound does not report NotFound()")
	}
	if !errors.Is(wrapped, ErrNotFound) || ErrNotFound.Error() != "orm: record not found" {
		t.Fatalf("ErrNotFound is %q and errors.Is = %v", ErrNotFound, errors.Is(wrapped, ErrNotFound))
	}
	for _, other := range []error{ErrClosed, ErrNoRowsAffected, ErrConstraint} {
		if errors.As(other, &missing) {
			t.Errorf("%v reports NotFound()", other)
		}
	}
}
