package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A deployment channel with no id, format or base_url, or one whose id is
// taken, is refused at start with exit 2, as the other config errors are
// (old TestManagedChannelsRejectsBadConfig).
func TestDeployChannelsRejectsBadConfig(t *testing.T) {
	const ok = "      format: openai\n      base_url: https://a.test\n"
	for name, channels := range map[string]string{
		"missing base_url": "    - id: a\n      format: openai\n",
		"missing format":   "    - id: a\n      base_url: https://a.test\n",
		"missing id":       "    - name: a\n" + ok,
		"duplicate id":     "    - id: a\n" + ok + "    - id: a\n      format: openai\n      base_url: https://b.test\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "deploy.yaml")
			if err := os.WriteFile(path, []byte("eino:\n  channels:\n"+channels), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := deployOfFile(path); err == nil || !strings.Contains(err.Error(), "eino.channels") {
				t.Fatalf("deployOfFile = %v, want an eino.channels error", err)
			}
			var stdout, stderr bytes.Buffer
			args := []string{"--state-dir", dir, "--dsn", "sqlite:" + dir, "-conf", path}
			if got := run(t.Context(), args, func(string) string { return "" }, &stdout, &stderr); got != 2 {
				t.Fatalf("exit = %d, want 2; stderr %s", got, stderr.String())
			}
		})
	}
}

func TestDeployChannelsCreditPoolYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	const validYAML = `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      currency: usd
      credits:
        grant: 5
        pool: " shared-pool "
    - id: ch-b
      format: openai
      base_url: https://b.test/v1
      currency: USD
      credits:
        grant: 5
        pool: shared-pool
`
	if err := os.WriteFile(path, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := deployOfFile(path)
	if err != nil {
		t.Fatalf("deployOfFile valid pool = %v", err)
	}
	if len(cfg.Channels) != 2 || cfg.Channels[0].CreditPool != " shared-pool " || cfg.Channels[1].CreditPool != "shared-pool" {
		t.Fatalf("channels = %+v", cfg.Channels)
	}

	for name, badYAML := range map[string]string{
		"mismatched grant": `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      credits:
        grant: 5
        pool: shared-pool
    - id: ch-b
      format: openai
      base_url: https://b.test/v1
      credits:
        grant: 10
        pool: shared-pool
`,
		"whitespace-only pool": `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      credits:
        grant: 5
        pool: "   "
`,
		"mixed empty and non-empty currency": `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      currency: USD
      credits:
        grant: 5
        pool: shared-pool
    - id: ch-b
      format: openai
      base_url: https://b.test/v1
      credits:
        grant: 5
        pool: shared-pool
`,
	} {
		t.Run(name, func(t *testing.T) {
			badPath := filepath.Join(t.TempDir(), "bad.yaml")
			if err := os.WriteFile(badPath, []byte(badYAML), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := deployOfFile(badPath); err == nil || !strings.Contains(err.Error(), "eino.channels") {
				t.Fatalf("deployOfFile %s = %v, want eino.channels error", name, err)
			}
		})
	}
}

func TestDeployChannelsTieredAndSearchPricingYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pricing.yaml")
	const validYAML = `eino:
  channels:
    - id: global
      name: Global
      currency: USD
      format: openai
      base_url: https://global.test/v1
      credits:
        grant: 5
      models:
        - id: model-tiered
          input_price: 2.2
          cached_price: 0.11
          cache_write_price: 2.75
          output_price: 11.0
          search_price: 0.011
          tiers:
            - above_tokens: 272000
              input_price: 4.4
              cached_price: 0.22
              cache_write_price: 5.5
              output_price: 16.5
`
	if err := os.WriteFile(path, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := deployOfFile(path)
	if err != nil {
		t.Fatalf("deployOfFile valid pricing = %v", err)
	}
	m0 := cfg.Channels[0].Models[0]
	if m0.Search != 0.011 || len(m0.Tiers) != 1 || m0.Tiers[0].AboveTokens != 272000 || m0.Tiers[0].Output != 16.5 {
		t.Fatalf("m0 = %+v", m0)
	}

	for name, badYAML := range map[string]string{
		"non-ascending tiers": `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      models:
        - id: m1
          input_price: 1
          tiers:
            - {above_tokens: 200000, input_price: 2}
            - {above_tokens: 100000, input_price: 3}
`,
		"negative search price": `eino:
  channels:
    - id: ch-a
      format: openai
      base_url: https://a.test/v1
      models:
        - {id: m1, input_price: 1, search_price: -0.01}
`,
	} {
		t.Run(name, func(t *testing.T) {
			badPath := filepath.Join(t.TempDir(), "bad.yaml")
			if err := os.WriteFile(badPath, []byte(badYAML), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := deployOfFile(badPath); err == nil || !strings.Contains(err.Error(), "eino.channels") {
				t.Fatalf("deployOfFile %s = %v, want eino.channels error", name, err)
			}
		})
	}
}
