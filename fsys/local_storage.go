package fsys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// LocalStorage is a disk in a directory on this machine.
type LocalStorage struct {
	// RootDirectory is the directory the disk's paths are relative to.
	RootDirectory string

	// BaseURL is where the disk is served over HTTP — APP_URL plus the
	// prefix fs.Provider mounts it at — and is what URL builds on. Empty
	// means nothing serves the disk, and URL says so rather than answering
	// with a filesystem path a browser cannot fetch.
	BaseURL string

	// URLDirs limits URL to files under these directories, for a disk of
	// which only part is served (fs.Provider's Public). Empty serves all of
	// it.
	URLDirs []string
}

// resolvePath returns a path that is contained by the storage root. It also
// checks symlinks in existing path components so a link cannot escape it.
func (ls *LocalStorage) resolvePath(storagePath string) (string, error) {
	if filepath.IsAbs(storagePath) {
		return "", fmt.Errorf("path %q must be relative to local storage root", storagePath)
	}

	root, err := filepath.Abs(ls.RootDirectory)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)
	if resolvedRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = filepath.Clean(resolvedRoot)
	}

	fullPath := filepath.Clean(filepath.Join(root, storagePath))
	if fullPath != root && !hasPathPrefix(fullPath, root) {
		return "", fmt.Errorf("path %q is outside local storage root", storagePath)
	}

	// EvalSymlinks requires the final path to exist. Check the nearest existing
	// parent when this operation is creating a new file or directory.
	//
	// The walk stops at the root and never climbs past it, which is the whole
	// of the fix for a bug this reported as a traversal attempt.
	//
	// A disk whose root does not exist yet is the ordinary state of a fresh
	// deployment: nothing has been written, so storage/app/public is not
	// there. Climbing above the root then finds the first directory that does
	// exist — storage, or the working directory — which is of course not
	// inside the root, and the old code called that "resolves outside local
	// storage root". The message sent you hunting for a path-traversal bug
	// when the real answer was "this directory has never been created", and
	// the two have nothing to do with each other.
	//
	// Stopping at the root is also exactly as strict: every component from
	// the root downwards is still resolved and checked, and the root itself
	// was already resolved above. What is above the root is not this disk's
	// business.
	checkPath := fullPath
	for {
		resolved, evalErr := filepath.EvalSymlinks(checkPath)
		if evalErr == nil {
			if resolved != root && !hasPathPrefix(filepath.Clean(resolved), root) {
				return "", fmt.Errorf("path %q resolves outside local storage root", storagePath)
			}
			break
		}
		if !os.IsNotExist(evalErr) {
			return "", evalErr
		}
		if checkPath == root {
			// The root does not exist. Nothing under it can escape it, and a
			// writer is about to create it.
			break
		}
		parent := filepath.Dir(checkPath)
		if parent == checkPath {
			break
		}
		checkPath = parent
	}

	return fullPath, nil
}

func hasPathPrefix(candidate, root string) bool {
	if root == string(filepath.Separator) {
		return filepath.IsAbs(candidate)
	}
	return len(candidate) > len(root) && candidate[:len(root)] == root && candidate[len(root)] == filepath.Separator
}

func NewLocalStorage(basePath string) *LocalStorage {
	if basePath == "" {
		var err error
		basePath, err = os.Getwd()
		if err != nil {
			panic(err)
		}
	}

	return &LocalStorage{
		RootDirectory: basePath,
	}
}

// Open opens the file for reading. The *os.File it returns is an
// io.ReadSeeker, which is what lets a server answer a Range request from it.
func (ls *LocalStorage) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fullPath, err := ls.resolvePath(path)
	if err != nil {
		return nil, err
	}
	return os.Open(fullPath)
}

// Write streams r into a temporary file beside the target and renames it into
// place, so a reader never sees half a file and a write that fails — the
// client went away mid-upload, the context was cancelled — leaves whatever was
// there before.
func (ls *LocalStorage) Write(ctx context.Context, path string, r io.Reader) error {
	fullPath, err := ls.resolvePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(fullPath), "."+filepath.Base(fullPath)+".*.tmp")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
		}
	}()
	if _, err := io.Copy(temp, contextReader{ctx: ctx, r: r}); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; a stored file is read by whatever
	// serves the disk, which need not be this process's user.
	if err := os.Chmod(temp.Name(), 0o644); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), fullPath); err != nil {
		return err
	}
	committed = true
	return nil
}

// Delete removes the file. One that is not there is not an error.
func (ls *LocalStorage) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullPath, err := ls.resolvePath(path)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Stat describes the file. A directory is reported as missing: a disk holds
// files, and a path that names a directory names no file.
func (ls *LocalStorage) Stat(ctx context.Context, path string) (FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return FileInfo{}, err
	}
	fullPath, err := ls.resolvePath(path)
	if err != nil {
		return FileInfo{}, err
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return FileInfo{}, err
	}
	if info.IsDir() {
		return FileInfo{}, &os.PathError{Op: "stat", Path: path, Err: ErrNotExist}
	}
	return FileInfo{Path: path, Size: info.Size(), ModTime: info.ModTime()}, nil
}

// Copy copies the file within the disk, through the same temporary-file
// rename as Write.
func (ls *LocalStorage) Copy(ctx context.Context, src, dst string) error {
	source, err := ls.Open(ctx, src)
	if err != nil {
		return err
	}
	defer source.Close()
	return ls.Write(ctx, dst, source)
}

// Move renames the file, creating the directory it moves into.
func (ls *LocalStorage) Move(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	from, err := ls.resolvePath(src)
	if err != nil {
		return err
	}
	to, err := ls.resolvePath(dst)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// URL is the file's address under BaseURL. It does no I/O, so it answers for
// a file that does not exist yet as readily as for one that does.
func (ls *LocalStorage) URL(_ context.Context, path string) (string, error) {
	if ls.BaseURL == "" {
		return "", fmt.Errorf("fsys: the local disk at %s is not served over HTTP, so a file on it has no URL; "+
			"serve it with fs.Provider's PublicDisk, or use TemporaryURL: %w", ls.RootDirectory, ErrUnsupported)
	}
	if len(ls.URLDirs) > 0 && !underAny(path, ls.URLDirs) {
		return "", fmt.Errorf("fsys: %q is outside the served directories %v, so it has no URL: %w", path, ls.URLDirs, ErrUnsupported)
	}
	return JoinURL(ls.BaseURL, path), nil
}

func underAny(path string, dirs []string) bool {
	for _, dir := range dirs {
		dir = strings.Trim(dir, "/")
		if dir == "" || dir == "." || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

// JoinURL appends a stored file's path to a base URL, escaping each segment
// and nothing else: "avatars/a b.png" under "https://cdn.example.com/media"
// is "https://cdn.example.com/media/avatars/a%20b.png".
func JoinURL(base, path string) string {
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.TrimRight(base, "/") + "/" + strings.Join(segments, "/")
}

// contextReader stops a copy at the next read after ctx is done, which is how
// a cancelled request stops a local write that io.Copy would otherwise run to
// the end of the body.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

var (
	_ Driver = (*LocalStorage)(nil)
	_ URLer  = (*LocalStorage)(nil)
	_ Copier = (*LocalStorage)(nil)
	_ Mover  = (*LocalStorage)(nil)
)
