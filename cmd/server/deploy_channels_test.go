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
