package cli

import (
	"errors"
	"fmt"
	"strings"
)

func validatePluginReleaseTag(pluginDir, version string) error {
	repository, err := gitOutput(pluginDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("plugin publishing requires a Git tag: %w", err)
	}
	repository = strings.TrimSpace(repository)
	currentCommit, err := gitOutput(repository, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	tagCommit, err := gitOutput(repository, "rev-parse", "--verify", "refs/tags/"+version+"^{commit}")
	if err != nil {
		return fmt.Errorf("create Git tag %s at the plugin source commit before publishing", version)
	}
	if strings.TrimSpace(tagCommit) != strings.TrimSpace(currentCommit) {
		return errors.New("the release tag must point to the current plugin source commit")
	}
	return nil
}
