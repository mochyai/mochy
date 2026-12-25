package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
)

// deployOfFile is deployOf over the deploy file at path, decoded as
// parseConfig decodes it, with the process environment. Layering the
// file's env section under it is parseConfig's (TestLoadChannelKeyFromEnv).
func deployOfFile(path string) (*wire.DeployConfig, string, error) {
	if path == "" {
		return deployOf(nil, path, os.Getenv)
	}
	f := &deployFile{}
	if err := readDeploy(path, f); err != nil {
		return nil, "", err
	}
	return deployOf(f, path, os.Getenv)
}

// memoryOfFile is memoryOf over the deploy file at path.
func memoryOfFile(path string) (memorydomain.Config, error) {
	if path == "" {
		return memoryOf(nil), nil
	}
	f := &deployFile{}
	if err := readDeploy(path, f); err != nil {
		return memorydomain.Config{}, err
	}
	return memoryOf(f), nil
}

// The deployment config file: the old YAML file and its JSON form give the
// same eino block; no file is the built-in catalog; the key leaves the
// file only as a Secret.
func TestLoadDeploy(t *testing.T) {
	const key = "sk-file-secret-9090"
	yamlFile := `
database: {dsn: ignored}
eino:
  default_model: m1
  channels:
    - id: official
      name: Official
      label: 官方
      user_id_field: user_id
      format: openai
      base_url: https://up.example/v1
      api_key: ` + key + `
      models:
        - id: m1
        - id: m2
          api_model_id: m2-up
          input_price: 2
          cached_price: 0.5
          cache_write_price: 3
          output_price: 8
      credits: {grant: 8.42}
  default_models:
    - {id: m1, name: M1, context_window: 1000}
`
	jsonFile := `{"server": {"log_level": "debug"}, "eino": {"default_model": "m1", "channels": [{"id": "official",
		"name": "Official", "label": "官方", "user_id_field": "user_id", "format": "openai", "base_url": "https://up.example/v1", "api_key": "` + key + `",
		"models": [{"id": "m1"}, {"id": "m2", "api_model_id": "m2-up", "input_price": 2, "cached_price": 0.5,
		"cache_write_price": 3, "output_price": 8}], "credits": {"grant": 8.42}}],
		"default_models": [{"id": "m1", "name": "M1", "context_window": 1000}]}}`
	dir := t.TempDir()
	for name, body := range map[string]string{"c.yaml": yamlFile, "c.json": jsonFile} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, skills, err := deployOfFile(path)
		if err != nil || skills != DefaultSkillsDir {
			t.Fatalf("%s: %v", name, err)
		}
		ch := got.Channels[0]
		if got.DefaultModel != "m1" || ch.ID != "official" || ch.Label != "官方" || ch.UserIDField != "user_id" || ch.Format != "openai" || ch.Key.Reveal() != key ||
			len(ch.Models) != 2 || !reflect.DeepEqual(ch.Models[1], wire.DeployBinding{ID: "m2", APIModelID: "m2-up", Input: 2, Cached: 0.5, CacheWrite: 3, Output: 8}) ||
			ch.Grant == nil || *ch.Grant != 8.42 ||
			len(got.DefaultModels) != 1 || got.DefaultModels[0] != (wire.DeployModel{ID: "m1", Name: "M1", ContextWindow: 1000}) {
			t.Fatalf("%s: %+v", name, got)
		}
		if s := fmt.Sprintf("%v %+v %#v", got, got, *got); strings.Contains(s, key) {
			t.Fatalf("%s: the key prints: %s", name, s)
		}
	}
	if got, skills, err := deployOfFile(""); err != nil || got == nil || len(got.Channels) != 0 || got.DefaultModel != "" ||
		got.Agent.ToolGroups != nil || skills != DefaultSkillsDir {
		t.Fatalf("no file = %+v %q %v", got, skills, err)
	}
	if _, _, err := deployOfFile(filepath.Join(dir, "missing.yaml")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file err = %v", err)
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("eino: [not, a, map"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := deployOfFile(bad); err == nil {
		t.Fatal("a malformed file loads")
	}
}

// eino.default_providers and default_models[].description (old
// internal/conf/conf.go DefaultProvider, DefaultModel) reach the config.
func TestLoadDeployCatalogDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	body := `
eino:
  default_models:
    - {id: m1, name: M1, description: Fast model, context_window: 1000}
  default_providers:
    - id: p1
      name: P1
      base_url: https://p1.example/v1
      supported_formats: [openai, anthropic]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err := deployOfFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DefaultModels) != 1 || got.DefaultModels[0] != (wire.DeployModel{ID: "m1", Name: "M1", ContextWindow: 1000, Description: "Fast model"}) {
		t.Errorf("default models %+v", got.DefaultModels)
	}
	want := wire.DeployProvider{ID: "p1", Name: "P1", BaseURL: "https://p1.example/v1", SupportedFormats: []string{"openai", "anthropic"}}
	if len(got.DefaultProviders) != 1 || !reflect.DeepEqual(got.DefaultProviders[0], want) {
		t.Errorf("default providers %+v, want [%+v]", got.DefaultProviders, want)
	}
}

// eino.agent_defaults and skills.dirs (old internal/conf/conf.go
// AgentDefaults, Skills): unset tools is nil (every group), [] none;
// thinking null, a switch or a level; skills.dirs joins with commas.
func TestLoadDeployAgentDefaults(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	got, skills, err := deployOfFile(write("a.yaml", `
skills:
  dirs: [/opt/skills, ./more]
eino:
  agent_defaults:
    system_prompt: Be brief.
    thinking: true
    tools: [runner, web]
    skills: [review]
`))
	a := got.Agent
	if err != nil || skills != "/opt/skills,./more" || a.Instructions != "Be brief." || a.Thinking != "high" ||
		a.ToolGroups == nil || !slices.Equal(*a.ToolGroups, []string{"runner", "web"}) || len(a.Skills) != 1 || a.Skills[0] != "review" {
		t.Fatalf("agent defaults %+v %q %v", a, skills, err)
	}
	for body, want := range map[string]struct {
		tools    []string
		unset    bool
		thinking string
	}{
		"eino: {agent_defaults: {tools: []}}":                {tools: []string{}},
		"eino: {agent_defaults: {thinking: false}}":          {unset: true, thinking: "off"},
		"eino: {agent_defaults: {thinking: xhigh}}":          {unset: true, thinking: "xhigh"},
		"eino: {agent_defaults: {thinking: ultra}}":          {unset: true, thinking: "ultra"},
		"eino: {agent_defaults: {thinking: null, tools: ~}}": {unset: true},
		"eino: {default_model: m1}":                          {unset: true},
	} {
		got, _, err := deployOfFile(write("b.yaml", body))
		if err != nil || (got.Agent.ToolGroups == nil) != want.unset || string(got.Agent.Thinking) != want.thinking ||
			(!want.unset && !slices.Equal(*got.Agent.ToolGroups, want.tools)) {
			t.Fatalf("%s: %+v %v", body, got.Agent, err)
		}
	}
	// Any level word loads, as old thinking.Parse; only a malformed one fails.
	for _, bad := range []string{"eino: {agent_defaults: {thinking: Ultra}}", "eino: {agent_defaults: {thinking: 3}}"} {
		if _, _, err := deployOfFile(write("c.yaml", bad)); err == nil {
			t.Fatalf("%s loads", bad)
		}
	}
}

// api_key_env names the variable holding a channel's key and replaces
// api_key, read when the config is loaded (old conf.go).
func TestLoadDeployAPIKeyEnv(t *testing.T) {
	t.Setenv("MOCHY_TEST_DEPLOY_KEY", "sk-from-env")
	for _, tc := range []struct{ name, body, want string }{
		{"env only", "api_key_env: MOCHY_TEST_DEPLOY_KEY", "sk-from-env"},
		{"env replaces api_key", "api_key: sk-inline\n      api_key_env: MOCHY_TEST_DEPLOY_KEY", "sk-from-env"},
		{"unset variable is no key", "api_key: sk-inline\n      api_key_env: MOCHY_TEST_DEPLOY_UNSET", ""},
		{"api_key alone", "api_key: sk-inline", "sk-inline"},
	} {
		path := filepath.Join(t.TempDir(), "k.yaml")
		body := "eino:\n  channels:\n    - id: official\n      format: openai\n      base_url: https://up.example/v1\n      " + tc.body + "\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, _, err := deployOfFile(path)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got.Channels) != 1 || got.Channels[0].Key.Reveal() != tc.want {
			t.Errorf("%s: channels %d, key %q; want %q", tc.name, len(got.Channels), got.Channels[0].Key.Reveal(), tc.want)
		}
	}
}

// Port of the old conf TestLoadChannelKeyFromEnv: a channel's key comes
// from the variable it names, which the file's own env section can
// provide (the process environment wins); otherwise from api_key.
func TestLoadChannelKeyFromEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`database: {dsn: "postgres://x"}
env:
  CHANNEL_KEY_SET: from-config-loses
  CHANNEL_KEY_FROM_CONFIG: from-config
eino:
  channels:
    - {id: a, format: openai, base_url: "https://a.test", api_key: literal, api_key_env: CHANNEL_KEY_SET}
    - {id: b, format: openai, base_url: "https://b.test", api_key_env: CHANNEL_KEY_FROM_CONFIG}
    - {id: c, format: openai, base_url: "https://c.test", api_key: literal}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	process := map[string]string{"CHANNEL_KEY_SET": "from-process"}
	cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", path}, func(k string) string { return process[k] }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"from-process", "from-config", "literal"} {
		if got := cfg.Deploy.Channels[i].Key.Reveal(); got != want {
			t.Errorf("channel %d key %q, want %q", i, got, want)
		}
	}
}

func TestLoadDeployIgnoresRemovedMaxElapsedWithWarning(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	yamlPath := write("legacy.yaml", `
eino:
  retry:
    max_retries: 2
    first_frame_timeout: 15s
    idle_timeout: 45s
    max_elapsed: 60s
  channels:
    - id: public
      retry:
        max_retries: 1
        first_frame_timeout: 8s
        idle_timeout: 60s
        max_elapsed: 60s
      models: [{id: m1}]
      sources:
        - id: s1
          format: openai
          base_url: https://one.example/v1
          api_key: k1
          models: [{id: m1}]
`)
	jsonPath := write("legacy.json", `{"eino":{"retry":{"max_retries":2,"first_frame_timeout":"15s","idle_timeout":"45s","max_elapsed":"60s"},
		"channels":[{"id":"public","retry":{"max_retries":1,"first_frame_timeout":"8s","idle_timeout":"60s","max_elapsed":"60s"},
		"models":[{"id":"m1"}],"sources":[{"id":"s1","format":"openai","base_url":"https://one.example/v1","api_key":"k1","models":[{"id":"m1"}]}]}]}}`)

	for _, tc := range []struct {
		name, path string
	}{
		{"yaml", yamlPath},
		{"json", jsonPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := deployOfFile(tc.path)
			if err != nil {
				t.Fatalf("deployOfFile: %v", err)
			}
			if got.Retry == nil || got.Retry.MaxRetries != 2 || got.Retry.FirstFrameTimeout != 15*time.Second || got.Retry.IdleTimeout != 45*time.Second {
				t.Fatalf("outer retry = %+v", got.Retry)
			}
			chRetry := got.Channels[0].Retry
			if chRetry == nil || chRetry.MaxRetries != 1 || chRetry.FirstFrameTimeout != 8*time.Second || chRetry.IdleTimeout != 60*time.Second {
				t.Fatalf("channel retry = %+v", chRetry)
			}
			cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", tc.path}, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			wantWarning(t, cfg, "eino.retry.max_elapsed")
			wantWarning(t, cfg, "eino.channels[public].retry.max_elapsed")
		})
	}

	t.Run("no warning without max_elapsed or with null", func(t *testing.T) {
		for _, body := range []string{
			"eino:\n  retry:\n    first_frame_timeout: 15s\n    idle_timeout: 60s\n",
			"eino:\n  retry:\n    idle_timeout: 60s\n    max_elapsed: null\n",
		} {
			p := write("clean.yaml", body)
			cfg, err := parseConfig([]string{"--state-dir", dir, "-conf", p}, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if len(cfg.Warnings) != 0 {
				t.Fatalf("unexpected warnings %q", cfg.Warnings)
			}
		}
	})

	t.Run("invalid remaining retry policy is still rejected", func(t *testing.T) {
		p := write("bad.yaml", "eino:\n  retry:\n    idle_timeout: -1s\n    max_elapsed: 60s\n")
		if _, _, err := deployOfFile(p); err == nil {
			t.Fatal("negative idle_timeout loaded")
		}
	})
}

func TestParseThinkingLevel(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   any
		want kernel.ThinkingLevel
		err  bool
	}{
		{"nil", nil, "", false},
		{"empty", "", "", false},
		{"true", true, kernel.ThinkingHigh, false},
		{"false", false, kernel.ThinkingOff, false},
		{"auto", "auto", kernel.ThinkingAuto, false},
		{"low", "low", kernel.ThinkingLow, false},
		{"custom", "deep-1_2", kernel.ThinkingLevel("deep-1_2"), false},
		{"uppercase", "High", "", true},
		{"too long", "aaaaaaaaaaaaaaaaaaaaa", "", true},
		{"number", 42, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseThinkingLevel(tc.in)
			if tc.err {
				if !errors.Is(err, errThinking) {
					t.Fatalf("parseThinkingLevel(%v) = (%q, %v), want errThinking", tc.in, got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parseThinkingLevel(%v) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
			}
		})
	}
}
