package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The memories block keeps defaults for what it leaves out, applies bounds,
// and still loads with retired keys in it; without a file memory is off.
func TestMemoryConfig(t *testing.T) {
	if cfg, err := memoryOfFile(""); err != nil || cfg.Enabled || !cfg.GenerateMemories || !cfg.UseMemories || cfg.MaxRolloutAgeDays != 10 {
		t.Fatalf("no file: %+v %v", cfg, err)
	}
	path := filepath.Join(t.TempDir(), "deploy.yaml")
	body := "memories:\n  enabled: true\n  state_dir: /data/memory-state\n  generate_memories: false\n  max_rollout_age_days: 500\n  max_rollouts_per_startup: 500\n  dedicated_tools: true\n  vector_pre_recall: true\n  min_rollout_idle_hours: 12\n  min_rate_limit_remaining_percent: 50\n  max_raw_memories_for_consolidation: 100\n  max_unused_days: 60\n  extract_model: small\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := memoryOfFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.GenerateMemories || !cfg.UseMemories || cfg.MaxRolloutAgeDays != 90 || cfg.ExtractModel != "small" || cfg.DrainFreeze {
		t.Fatalf("config %+v", cfg)
	}
	if err := os.WriteFile(path, []byte("memories:\n  enabled: true\n  drain_freeze: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = memoryOfFile(path)
	if err != nil || !cfg.DrainFreeze {
		t.Fatalf("drain_freeze config = (%+v, %v), want DrainFreeze=true", cfg, err)
	}
	if err := os.WriteFile(path, []byte("memories: [1]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := memoryOfFile(path); err == nil {
		t.Fatal("a malformed block loaded")
	}
}

// A key of the memories block that is not a setting, retired or misspelt,
// is one warning each, in order, and never stops the server.
func TestMemoryUnknownKeysWarn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	body := "memories:\n  enabled: true\n  state_dir: /data/memory-state\n  max_rollouts_per_startup: 500\n  dedicated_tools: true\n  vector_pre_recall: true\n  min_rollout_idle_hours: 12\n  min_rate_limit_remaining_percent: 50\n  max_raw_memories_for_consolidation: 100\n  max_unused_days: 60\n  extract_modle: small\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", path}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	want := []string{}
	for _, k := range []string{"dedicated_tools", "extract_modle", "max_raw_memories_for_consolidation", "max_rollouts_per_startup",
		"max_unused_days", "min_rate_limit_remaining_percent", "min_rollout_idle_hours", "state_dir", "vector_pre_recall"} {
		want = append(want, "memories."+k+" is not a setting; ignored")
	}
	if !slices.Equal(cfg.Warnings, want) {
		t.Fatalf("warnings = %q\nwant %q", cfg.Warnings, want)
	}
	if !cfg.Memory.Enabled || cfg.Memory.ExtractModel != "" {
		t.Fatalf("memory = %+v, want enabled with no extract model", cfg.Memory)
	}
}

func TestMemoryDisableOnExternalContextWarning(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	warnCases := []struct {
		name, file, body string
	}{
		{"yaml true", "true.yaml", "memories:\n  enabled: true\n  disable_on_external_context: true\n"},
		{"yaml false", "false.yaml", "memories:\n  enabled: true\n  disable_on_external_context: false\n"},
		{"json true", "true.json", `{"memories":{"enabled":true,"disable_on_external_context":true}}`},
		{"json false", "false.json", `{"memories":{"enabled":true,"disable_on_external_context":false}}`},
	}
	for _, tc := range warnCases {
		t.Run(tc.name, func(t *testing.T) {
			p := write(tc.file, tc.body)
			memCfg, err := memoryOfFile(p)
			if err != nil || !memCfg.Enabled {
				t.Fatalf("memoryOfFile = (%+v, %v), want enabled without error", memCfg, err)
			}
			cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", p}, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if len(cfg.Warnings) != 1 {
				t.Fatalf("warnings = %q, want 1", cfg.Warnings)
			}
			wantWarning(t, cfg, "memories.disable_on_external_context")
		})
	}

	quietCases := []struct {
		name, file, body string
	}{
		{"yaml omitted", "omit.yaml", "memories:\n  enabled: true\n"},
		{"yaml null", "null.yaml", "memories:\n  enabled: true\n  disable_on_external_context: null\n"},
		{"json omitted", "omit.json", `{"memories":{"enabled":true}}`},
		{"json null", "null.json", `{"memories":{"enabled":true,"disable_on_external_context":null}}`},
	}
	for _, tc := range quietCases {
		t.Run(tc.name, func(t *testing.T) {
			p := write(tc.file, tc.body)
			if _, err := memoryOfFile(p); err != nil {
				t.Fatalf("memoryOfFile: %v", err)
			}
			cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", p}, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if len(cfg.Warnings) != 0 {
				t.Fatalf("unexpected warnings %q", cfg.Warnings)
			}
		})
	}
}
