// Package fsys provides explicitly scoped file tools over one of the
// application's disks. The caller chooses the tenant or workspace root before
// exposing tools to an agent.
package fsys

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"lemmego.org/ai"
)

// Storage is the part of a disk the tools use. A disk — c.Disk("local"),
// fs.Use(ctx, "local"), any app.Disk — satisfies it as it is.
type Storage interface {
	Read(ctx context.Context, path string) (io.ReadCloser, error)
	Put(ctx context.Context, path string, data []byte) error
	Delete(ctx context.Context, path string) error
}

const DefaultMaxFileBytes int64 = 1 << 20

type readInput struct {
	Path string `json:"path"`
}

type writeInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// NewTools builds read_file, write_file, and delete_file tools rooted at a
// caller-selected storage prefix. The root must be derived from trusted
// application state, such as the authenticated tenant ID. Writes and deletes
// require explicit approval by default.
func NewTools(storage Storage, root string, maxFileBytes int64) ([]ai.Tool, error) {
	if storage == nil {
		return nil, fmt.Errorf("%w: storage is required", ai.ErrInvalidInput)
	}
	root, err := cleanRoot(root)
	if err != nil {
		return nil, err
	}
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultMaxFileBytes
	}
	readSchema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Relative path inside the assigned storage area"}},"required":["path"],"additionalProperties":false}`)
	writeSchema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Relative path inside the assigned storage area"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`)
	read, err := ai.NewTool("read_file", "Read a file from the assigned storage area", readSchema,
		func(input readInput) error { _, err := resolve(root, input.Path); return err },
		func(ctx context.Context, input readInput) (string, error) {
			name, _ := resolve(root, input.Path)
			file, err := storage.Read(ctx, name)
			if err != nil {
				return "", err
			}
			defer file.Close()
			content, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
			if err != nil {
				return "", err
			}
			if int64(len(content)) > maxFileBytes {
				return "", fmt.Errorf("%w: file exceeds the %d byte read limit", ai.ErrInvalidInput, maxFileBytes)
			}
			return string(content), nil
		},
	)
	if err != nil {
		return nil, err
	}
	write, err := ai.NewTool("write_file", "Write a file in the assigned storage area", writeSchema,
		func(input writeInput) error {
			if _, err := resolve(root, input.Path); err != nil {
				return err
			}
			if int64(len(input.Content)) > maxFileBytes {
				return fmt.Errorf("%w: file exceeds the %d byte write limit", ai.ErrInvalidInput, maxFileBytes)
			}
			return nil
		},
		func(ctx context.Context, input writeInput) (string, error) {
			name, _ := resolve(root, input.Path)
			if err := storage.Put(ctx, name, []byte(input.Content)); err != nil {
				return "", err
			}
			return fmt.Sprintf("Wrote %d bytes.", len(input.Content)), nil
		}, ai.WithApprovalRequired(),
	)
	if err != nil {
		return nil, err
	}
	delete, err := ai.NewTool("delete_file", "Delete a file from the assigned storage area", readSchema,
		func(input readInput) error { _, err := resolve(root, input.Path); return err },
		func(ctx context.Context, input readInput) (string, error) {
			name, _ := resolve(root, input.Path)
			if err := storage.Delete(ctx, name); err != nil {
				return "", err
			}
			return "File deleted.", nil
		}, ai.WithApprovalRequired(),
	)
	if err != nil {
		return nil, err
	}
	return []ai.Tool{read, write, delete}, nil
}

func cleanRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" || strings.Contains(root, `\`) || path.IsAbs(root) {
		return "", fmt.Errorf("%w: storage root must be a relative directory prefix", ai.ErrInvalidInput)
	}
	cleaned := path.Clean(root)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: storage root must not escape its storage namespace", ai.ErrInvalidInput)
	}
	return cleaned, nil
}

func resolve(root, relative string) (string, error) {
	relative = strings.TrimSpace(relative)
	if relative == "" || strings.Contains(relative, `\`) || path.IsAbs(relative) {
		return "", fmt.Errorf("%w: file path must be relative to its assigned storage area", ai.ErrInvalidInput)
	}
	cleaned := path.Clean(relative)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: file path escapes its assigned storage area", ai.ErrInvalidInput)
	}
	return path.Join(root, cleaned), nil
}
