package cli

import (
	"errors"
	"io/fs"
	"os"
)

type fileSnapshot struct {
	path    string
	content []byte
	mode    fs.FileMode
	exists  bool
}

func captureFileSnapshot(path string) (fileSnapshot, error) {
	snapshot := fileSnapshot{path: path}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return snapshot, err
	}
	snapshot.content, snapshot.mode, snapshot.exists = content, info.Mode().Perm(), true
	return snapshot, nil
}

func (s fileSnapshot) Restore() error {
	if s.exists {
		return os.WriteFile(s.path, s.content, s.mode)
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func capturePluginLinkFiles() ([]fileSnapshot, error) {
	paths := []string{"go.work", "go.work.sum", ".lemmego/plugins.json", ".lemmego/plugins.local.json", "internal/plugins/linked_plugins.go"}
	snapshots := make([]fileSnapshot, 0, len(paths))
	for _, path := range paths {
		snapshot, err := captureFileSnapshot(path)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

func restoreFileSnapshots(snapshots []fileSnapshot) error {
	var restoreErrors []error
	for _, snapshot := range snapshots {
		restoreErrors = append(restoreErrors, snapshot.Restore())
	}
	return errors.Join(restoreErrors...)
}

type goModuleFiles struct {
	mod     []byte
	modMode fs.FileMode
	sum     []byte
	sumMode fs.FileMode
	hasSum  bool
}

func captureGoModuleFiles() (goModuleFiles, error) {
	state := goModuleFiles{}
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		return state, err
	}
	info, err := os.Stat("go.mod")
	if err != nil {
		return state, err
	}
	state.mod, state.modMode = mod, info.Mode().Perm()
	sum, err := os.ReadFile("go.sum")
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	info, err = os.Stat("go.sum")
	if err != nil {
		return state, err
	}
	state.sum, state.sumMode, state.hasSum = sum, info.Mode().Perm(), true
	return state, nil
}

func (s goModuleFiles) Restore() error {
	if err := os.WriteFile("go.mod", s.mod, s.modMode); err != nil {
		return err
	}
	if s.hasSum {
		return os.WriteFile("go.sum", s.sum, s.sumMode)
	}
	if err := os.Remove("go.sum"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
