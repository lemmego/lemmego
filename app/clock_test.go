package app

import (
	"context"
	"testing"
	"time"
)

func TestNowReadsTheApplicationsClock(t *testing.T) {
	a := Configure().(*application)
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	a.Clock().Freeze(at)

	if got := Now(ContextWithApp(context.Background(), a)); !got.Equal(at) {
		t.Fatalf("app.Now read %v from a context carrying the application, want its frozen %v", got, at)
	}
	if got := (&Ctx{app: a}).Now(); !got.Equal(at) {
		t.Fatalf("c.Now read %v, want the application's frozen %v", got, at)
	}
	other := Configure().(*application)
	if got := Now(ContextWithApp(context.Background(), other)); got.Equal(at) {
		t.Fatal("another application's clock was frozen too")
	}
	if got := Now(context.Background()); got.Equal(at) || time.Since(got) > time.Second {
		t.Fatalf("app.Now with no application read %v, want the system clock", got)
	}
	if got := (&Ctx{}).Now(); time.Since(got) > time.Second {
		t.Fatalf("c.Now with no application read %v, want the system clock", got)
	}
}
