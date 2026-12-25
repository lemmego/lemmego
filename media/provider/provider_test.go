package provider

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/media"
)

type testStore struct{}

func (testStore) Put(context.Context, string, []byte) error { return nil }
func (testStore) Read(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (testStore) Delete(context.Context, string) error         { return nil }
func (testStore) Exists(context.Context, string) (bool, error) { return false, nil }

func TestStoreForHandlesCustomStoreOutcomes(t *testing.T) {
	wantErr := errors.New("disk unavailable")
	tests := []struct {
		name     string
		storeFor func() (media.Store, error)
		wantErr  string
	}{
		{name: "success", storeFor: func() (media.Store, error) { return testStore{}, nil }},
		{name: "error", storeFor: func() (media.Store, error) { return nil, wantErr }, wantErr: "media: building the store: disk unavailable"},
		{name: "nil store", storeFor: func() (media.Store, error) { return nil, nil }, wantErr: "media: StoreFor returned no store"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Provider{StoreFor: func(_ app.App) (media.Store, error) { return tt.storeFor() }}
			got, err := p.store(nil, "")
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("store error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got == nil {
				t.Fatalf("store = %v, %v; want non-nil store", got, err)
			}
		})
	}
}
