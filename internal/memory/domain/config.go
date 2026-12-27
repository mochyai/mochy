// Package domain is memory's pure rules: the memory root's layout, topic
// cards and their frontmatter, deterministic summary selection and markerless
// edit classification, token budgets, increment scheduling, and the
// deployment configuration. Extraction evidence and secret redaction keep
// Codex memory's rules (openai/codex@6ae8b8aa7c608730d4315d59c5c081897ae02780,
// Apache-2.0; see UPSTREAM.md and LICENSE.codex).
package domain

// The memory root, relative to the owner's cloud space, and the files the
// previous release kept there, read when migrating.
const (
	CloudRoot          = ".agents/memories"
	SummaryFile        = "memory_summary.md"
	NotesDir           = "extensions/ad_hoc/notes"
	ScanLimit          = 5000
	ReadinessThreshold = 20
)

// Config holds active memory deployment settings. Enabled is the deployment
// switch; GenerateMemories selects new sessions' eligibility; UseMemories
// controls opening-epoch injection; MaxRolloutAgeDays bounds cold-start
// backfill; ExtractModel and ConsolidationModel supply the deployment's
// default memory model when the owner chose none.
type Config struct {
	Enabled            bool
	GenerateMemories   bool
	UseMemories        bool
	MaxRolloutAgeDays  int
	ExtractModel       string
	ConsolidationModel string
	DrainFreeze        bool
}

// DefaultMemoryModel is the deployment's memory model for owners who chose
// none: ConsolidationModel, else ExtractModel.
func (c Config) DefaultMemoryModel() string {
	if c.ConsolidationModel != "" {
		return c.ConsolidationModel
	}
	return c.ExtractModel
}

// DefaultConfig is the default configuration with memory off.
func DefaultConfig() Config {
	return Config{GenerateMemories: true, UseMemories: true, MaxRolloutAgeDays: 10}
}

// Normalize applies fixed bounds after decoding.
func (c *Config) Normalize() {
	c.MaxRolloutAgeDays = min(max(c.MaxRolloutAgeDays, 0), 90)
}
