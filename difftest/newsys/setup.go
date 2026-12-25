package newsys

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const testModel = "difftest-model"

// writeDeploy writes a deployment config in dir pointing the test channel at
// upstream and returns its path for --deploy-config.
func writeDeploy(dir, upstream string, machines bool) (string, error) {
	cfg := map[string]any{
		"eino": map[string]any{
			"default_model": testModel,
			"channels": []any{map[string]any{
				"id":       "difftest",
				"name":     "difftest",
				"format":   "openai",
				"base_url": upstream,
				"api_key":  "x",
				"models":   []any{map[string]any{"id": testModel}},
			}},
		},
		"titles": map[string]any{"enabled": false},
	}
	if machines {
		cfg["server"] = map[string]any{"base_url": "http://127.0.0.1"}
		cfg["machines"] = map[string]any{"enabled": true, "allow_unauthenticated_loopback": true}
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "deploy.json")
	return path, os.WriteFile(path, raw, 0o600)
}
