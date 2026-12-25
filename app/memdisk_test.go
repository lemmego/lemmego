package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// memDisk is an in-memory Disk for this package's tests, which cannot import
// lemmego.org/fs (it imports this package).
type memDisk struct {
	mu      sync.Mutex
	name    string
	files   map[string][]byte
	baseURL string
	readErr error
	// writers records the dynamic type of each reader Write was handed.
	writers []string
}

func newMemDisk(name string) *memDisk { return &memDisk{name: name, files: map[string][]byte{}} }

func (d *memDisk) Name() string   { return d.name }
func (d *memDisk) Driver() string { return "memory" }

func (d *memDisk) Read(_ context.Context, path string) (io.ReadCloser, error) {
	data, err := d.Get(context.Background(), path)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (d *memDisk) Get(_ context.Context, path string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.readErr != nil {
		return nil, d.readErr
	}
	data, ok := d.files[path]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, os.ErrNotExist)
	}
	return data, nil
}

func (d *memDisk) Write(_ context.Context, path string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writers = append(d.writers, fmt.Sprintf("%T", r))
	d.files[path] = data
	return nil
}

func (d *memDisk) Put(ctx context.Context, path string, data []byte) error {
	return d.Write(ctx, path, bytes.NewReader(data))
}

func (d *memDisk) Delete(_ context.Context, path string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.files, path)
	return nil
}

func (d *memDisk) Exists(ctx context.Context, path string) (bool, error) {
	_, err := d.Get(ctx, path)
	return err == nil, nil
}

func (d *memDisk) Size(ctx context.Context, path string) (int64, error) {
	data, err := d.Get(ctx, path)
	return int64(len(data)), err
}

func (d *memDisk) Copy(ctx context.Context, src, dst string) error {
	data, err := d.Get(ctx, src)
	if err != nil {
		return err
	}
	return d.Put(ctx, dst, data)
}

func (d *memDisk) Move(ctx context.Context, src, dst string) error {
	if err := d.Copy(ctx, src, dst); err != nil {
		return err
	}
	return d.Delete(ctx, src)
}

func (d *memDisk) URL(_ context.Context, path string) (string, error) {
	if d.baseURL == "" {
		return "", errors.ErrUnsupported
	}
	return d.baseURL + "/" + path, nil
}

func (d *memDisk) TemporaryURL(_ context.Context, path string, ttl time.Duration) (string, error) {
	return fmt.Sprintf("https://signed.test/%s?ttl=%d", path, int(ttl.Seconds())), nil
}

// memFileSystem serves one disk under every name.
type memFileSystem struct{ disk Disk }

func (f memFileSystem) Disk(...string) (Disk, error) { return f.disk, nil }

var _ Disk = (*memDisk)(nil)
