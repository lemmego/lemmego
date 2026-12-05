package shared

import (
	"strings"
	"testing"
)

func TestValidationErrorsFormatsAsJSON(t *testing.T) {
	got := (ValidationErrors{"email": {"required", "invalid"}}).Error()
	if !strings.Contains(got, `"email":["required","invalid"]`) {
		t.Fatalf("ValidationErrors.Error() = %s", got)
	}
}
