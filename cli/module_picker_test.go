package cli

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
)

func updatePickerForm(form *huh.Form, msg tea.Msg) *huh.Form {
	model, cmd := form.Update(msg)
	form = model.(*huh.Form)
	doPickerUpdates(form, cmd)
	return form
}

func doPickerUpdates(form *huh.Form, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	var cmds []tea.Cmd
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, subcommand := range msg {
			doPickerUpdates(form, subcommand)
		}
		return
	default:
		_, result := form.Update(msg)
		cmds = append(cmds, result)
	}
	doPickerUpdates(form, tea.Batch(cmds...))
}

func TestOptionalModulePickerKeepsCaretAfterSelectingModule(t *testing.T) {
	cfg := ProjectConfig{
		SQLDriver:   SQLSQLite,
		CacheDriver: CacheFile,
		EnableAuth:  true,
	}
	picker := optionalModulePicker(&cfg)
	form := huh.NewForm(huh.NewGroup(picker))
	doPickerUpdates(form, form.Init())

	form = updatePickerForm(form, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if len(cfg.Modules) != 1 || cfg.Modules[0] != ModuleAuthz {
		t.Fatalf("first selection = %v, want [%q]", cfg.Modules, ModuleAuthz)
	}

	for range 2 {
		form = updatePickerForm(form, tea.KeyMsg{Type: tea.KeyDown})
	}
	if got, ok := picker.Hovered(); !ok || got != ModuleI18n {
		t.Fatalf("caret before selection = %q, %v; want %q", got, ok, ModuleI18n)
	}

	form = updatePickerForm(form, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if len(cfg.Modules) == 0 || cfg.Modules[len(cfg.Modules)-1] != ModuleI18n {
		t.Fatalf("selected modules = %v, want %q selected", cfg.Modules, ModuleI18n)
	}
	if got, ok := picker.Hovered(); !ok || got != ModuleI18n {
		t.Fatalf("caret after selection = %q, %v; want it to remain on %q", got, ok, ModuleI18n)
	}
}
