package fsys

import (
	"bytes"
	"context"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// MemoryStorage is a disk held in memory: for tests, and for a process that
// wants scratch space nobody else reads.
type MemoryStorage struct {
	mu    sync.RWMutex
	files map[string]memoryFile

	// Now is the clock a write is stamped with; time.Now when nil. The disk
	// fake sets it to the application's clock.
	Now func() time.Time
}

type memoryFile struct {
	data    []byte
	modTime time.Time
}

// NewMemoryStorage returns an empty in-memory disk.
func NewMemoryStorage() *MemoryStorage {
	return &MemoryStorage{files: make(map[string]memoryFile)}
}

func (m *MemoryStorage) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Open returns a reader over a copy of the file as it is now. The reader is an
// io.ReadSeeker.
func (m *MemoryStorage) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	file, ok := m.files[path]
	m.mu.RUnlock()
	if !ok {
		return nil, &os.PathError{Op: "open", Path: path, Err: ErrNotExist}
	}
	return nopSeekCloser{bytes.NewReader(file.data)}, nil
}

// Write reads r to the end and stores what it yielded. A reader that fails
// stores nothing.
func (m *MemoryStorage) Write(ctx context.Context, path string, r io.Reader) error {
	data, err := io.ReadAll(contextReader{ctx: ctx, r: r})
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = make(map[string]memoryFile)
	}
	m.files[path] = memoryFile{data: data, modTime: m.now()}
	return nil
}

// Delete removes the file. One that is not there is not an error.
func (m *MemoryStorage) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, path)
	return nil
}

// Stat describes the file.
func (m *MemoryStorage) Stat(ctx context.Context, path string) (FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return FileInfo{}, err
	}
	m.mu.RLock()
	file, ok := m.files[path]
	m.mu.RUnlock()
	if !ok {
		return FileInfo{}, &os.PathError{Op: "stat", Path: path, Err: ErrNotExist}
	}
	return FileInfo{Path: path, Size: int64(len(file.data)), ModTime: file.modTime}, nil
}

// Copy copies the file's contents to dst.
func (m *MemoryStorage) Copy(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	file, ok := m.files[src]
	if !ok {
		return &os.PathError{Op: "copy", Path: src, Err: ErrNotExist}
	}
	m.files[dst] = memoryFile{data: bytes.Clone(file.data), modTime: m.now()}
	return nil
}

// Move renames the file.
func (m *MemoryStorage) Move(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	file, ok := m.files[src]
	if !ok {
		return &os.PathError{Op: "move", Path: src, Err: ErrNotExist}
	}
	delete(m.files, src)
	m.files[dst] = file
	return nil
}

// Paths lists the stored files under prefix ("" for all of them), sorted. A
// prefix that does not end in "/" is a directory all the same: "avatars"
// lists "avatars/1.png" and not "avatars-old/1.png".
func (m *MemoryStorage) Paths(prefix string) []string {
	prefix = strings.Trim(prefix, "/")
	m.mu.RLock()
	defer m.mu.RUnlock()
	paths := make([]string, 0, len(m.files))
	for path := range m.files {
		if prefix == "" || strings.HasPrefix(path, prefix+"/") {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

var (
	_ Driver = (*MemoryStorage)(nil)
	_ Copier = (*MemoryStorage)(nil)
	_ Mover  = (*MemoryStorage)(nil)
)
