package cli

import (
	"errors"
	"io/fs"
	"os"
)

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
