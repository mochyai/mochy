package docker

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// resolveDockerHost returns the Docker host from the active Docker CLI context.
// Returns "" if DOCKER_HOST is set, context is "default"/empty, or any error occurs.
func resolveDockerHost() string {
	if os.Getenv("DOCKER_HOST") != "" {
		return ""
	}

	configDir := os.Getenv("DOCKER_CONFIG")
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		configDir = filepath.Join(home, ".docker")
	}

	raw, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		return ""
	}
	var cfg struct {
		CurrentContext string `json:"currentContext"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.CurrentContext == "" || cfg.CurrentContext == "default" {
		return ""
	}

	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.CurrentContext)))
	metaPath := filepath.Join(configDir, "contexts", "meta", hash, "meta.json")

	raw, err = os.ReadFile(metaPath)
	if err != nil {
		return ""
	}
	var meta struct {
		Endpoints map[string]struct {
			Host string `json:"Host"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ""
	}
	ep, ok := meta.Endpoints["docker"]
	if !ok {
		return ""
	}
	return ep.Host
}
