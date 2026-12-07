package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

type projectMetadata struct {
	Schema       int      `json:"schema"`
	Capabilities []string `json:"capabilities"`
}

func writeProjectMetadata(config ProjectConfig, root string) error {
	normalize(&config)
	metadata := projectMetadata{Schema: 1}
	add := func(capability string, enabled bool) {
		if enabled {
			metadata.Capabilities = append(metadata.Capabilities, capability)
		}
	}
	add("database:sql:"+string(config.SQLDriver), config.HasDatabase())
	add("persistence:"+string(config.ORM), config.ORM != OrmNone)
	add("cache:"+string(config.CacheDriver), config.HasCache())
	add("queue:"+string(config.QueueDriver), config.HasQueue())
	add("session:"+string(config.SessionDriver), config.SessionDriver != "none")
	add("filesystem:"+string(config.FilesystemDisk), config.FilesystemDisk != "none")
	add("frontend:"+string(config.Frontend), config.Preset == PresetMVC)
	add("auth", config.EnableAuth && config.HasDatabase())
	for _, module := range config.Modules {
		metadata.Capabilities = append(metadata.Capabilities, "module:"+string(module))
	}
	sort.Strings(metadata.Capabilities)
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, ".lemmego", "project.json")
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readProjectCapabilities(root string) (map[string]bool, bool, error) {
	path := filepath.Join(root, ".lemmego", "project.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var metadata projectMetadata
	if err = json.Unmarshal(data, &metadata); err != nil {
		return nil, false, err
	}
	if metadata.Schema != 1 {
		return nil, false, fmt.Errorf("unsupported project metadata schema %d", metadata.Schema)
	}
	capabilities := make(map[string]bool, len(metadata.Capabilities))
	for _, capability := range metadata.Capabilities {
		capabilities[capability] = true
	}
	return capabilities, true, nil
}
