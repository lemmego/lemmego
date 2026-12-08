package cli

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
)

var pluginLink = &cobra.Command{Use: "link <plugin-directory>", Short: "Link a local plugin Go module into this application workspace", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if !isLemmegoProject() {
		return errors.New("this does not appear to be a Lemmego project directory")
	}
	path, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	m, err := readPluginManifest(path)
	if err != nil {
		return err
	}
	if err = validatePluginManifest(m); err != nil {
		return err
	}
	module, err := readGoModulePath(path)
	if err != nil {
		return err
	}
	if module != m.GoModule {
		return fmt.Errorf("plugin manifest module %q does not match go.mod module %q", m.GoModule, module)
	}
	if err = requireLinkedPluginHook(); err != nil {
		return err
	}
	links, err := readPluginLinks()
	if err != nil {
		return err
	}
	set, err := readPluginSet()
	if err != nil {
		return err
	}
	if existing, found := set[m.ID]; found && existing != module {
		return fmt.Errorf("plugin id %q is already registered to module %q", m.ID, existing)
	}
	if current, ok := links[m.ID]; ok && current.Path != path {
		return fmt.Errorf("plugin %q is already linked from %s; unlink it before changing the source", m.ID, current.Path)
	}
	moduleState, err := captureGoModuleFiles()
	if err != nil {
		return err
	}
	linkFiles, err := capturePluginLinkFiles()
	if err != nil {
		return err
	}
	rollback := func(cause error) error {
		return errors.Join(cause, moduleState.Restore(), restoreFileSnapshots(linkFiles))
	}
	if err = ensurePluginWorkspace(); err != nil {
		return rollback(err)
	}
	previous, hadPrevious, err := moduleRequirement(module)
	if err != nil {
		return rollback(err)
	}
	if existing, ok := links[m.ID]; ok {
		previous, hadPrevious = existing.PreviousVersion, existing.HadPrevious
	}
	if !hadPrevious {
		if err = runGo(false, "mod", "edit", "-require", module+"@v0.0.0").Run(); err != nil {
			return rollback(fmt.Errorf("adding plugin module requirement: %w", err))
		}
	}
	if err = runGo(true, "work", "use", path).Run(); err != nil {
		return rollback(fmt.Errorf("adding local module to Go workspace: %w", err))
	}
	links[m.ID] = localPluginLink{Path: path, PreviousVersion: previous, HadPrevious: hadPrevious}
	set[m.ID] = module
	if err = writePluginLinks(links); err != nil {
		return rollback(err)
	}
	if err = writePluginSet(set); err != nil {
		return rollback(err)
	}
	if err = syncLinkedPlugins(); err != nil {
		return rollback(err)
	}
	return nil
}}

var pluginUnlink = &cobra.Command{Use: "unlink <plugin-id>", Short: "Remove a local plugin workspace override", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if !isLemmegoProject() {
		return errors.New("this does not appear to be a Lemmego project directory")
	}
	links, err := readPluginLinks()
	if err != nil {
		return err
	}
	link, ok := links[args[0]]
	if !ok {
		return fmt.Errorf("plugin %q has no local link", args[0])
	}
	set, err := readPluginSet()
	if err != nil {
		return err
	}
	module := set[args[0]]
	if module == "" {
		manifest, manifestErr := readPluginManifest(link.Path)
		if manifestErr != nil {
			return fmt.Errorf("plugin %q has no registered module and its local checkout is unavailable: %w", args[0], manifestErr)
		}
		if err = validatePluginManifest(manifest); err != nil {
			return err
		}
		module = manifest.GoModule
	}
	moduleState, err := captureGoModuleFiles()
	if err != nil {
		return err
	}
	linkFiles, err := capturePluginLinkFiles()
	if err != nil {
		return err
	}
	rollback := func(cause error) error {
		return errors.Join(cause, moduleState.Restore(), restoreFileSnapshots(linkFiles))
	}
	if err = runGo(true, "work", "edit", "-dropuse", link.Path).Run(); err != nil {
		return rollback(fmt.Errorf("removing local Go workspace module: %w", err))
	}
	if link.HadPrevious {
		err = runGo(false, "mod", "edit", "-require", module+"@"+link.PreviousVersion).Run()
	} else {
		err = runGo(false, "mod", "edit", "-droprequire", module).Run()
	}
	if err != nil {
		return rollback(fmt.Errorf("restoring plugin module requirement: %w", err))
	}
	delete(links, args[0])
	if !link.HadPrevious {
		delete(set, args[0])
	}
	if err = writePluginSet(set); err != nil {
		return rollback(err)
	}
	if err = writePluginLinks(links); err != nil {
		return rollback(err)
	}
	if err = syncLinkedPlugins(); err != nil {
		return rollback(err)
	}
	return nil
}}
