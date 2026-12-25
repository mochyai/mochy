// Package sql stores agent presets and per-tree drafts on the store seam.
// Its SQL is written once; engine differences stay in store. Built-in
// agents are derived in code (domain.Builtins) and have no rows.
package sql

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the agent tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "agent", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// Hint payload topics, telling a client which agent state to re-read.
const (
	topicPresets               = "agent.presets"
	topicDraft                 = "agent.draft"
	topicBranchSelectionPrefix = "agent.branch_selection:"
)

// Store implements app.Presets, app.PresetOrder and app.Promotions; its
// Bind is the app.Binder. clock stamps when a preset row is written.
type Store struct {
	db    store.DB
	clock kernel.Clock
}

var (
	_ app.Presets     = (*Store)(nil)
	_ app.PresetOrder = (*Store)(nil)
	_ app.Promotions  = (*Store)(nil)
	_ app.Binder      = (*Store)(nil).Bind
	_ app.ReadBinder  = (*Store)(nil).BindRead
)

func New(db store.DB, clock kernel.Clock) *Store { return &Store{db: db, clock: clock} }

// Bind returns the Repos of tx; they live no longer than tx.
func (s *Store) Bind(tx store.Tx) app.Repos {
	return app.Repos{
		Drafts:           drafts{sn: tx, tx: tx, hints: s.db.Hints()},
		BranchSelections: branchSelections{sn: tx, tx: tx, hints: s.db.Hints()},
	}
}

// BindRead returns read-only Repos bound to snapshot sn; writes fail if called.
func (s *Store) BindRead(sn store.Snapshot) app.Repos {
	return app.Repos{
		Drafts:           drafts{sn: sn},
		BranchSelections: branchSelections{sn: sn},
	}
}

// publish registers the account-pref-changed Hint in tx; it is delivered
// only after commit.
func publish(h store.Hints, tx store.Tx, p actdomain.PrefHint) error {
	b, err := p.Encode()
	if err != nil {
		return err
	}
	if err := h.Publish(tx, actdomain.PrefTopic, b); err != nil {
		return fmt.Errorf("agent: publish %s hint: %w", p.Topic, err)
	}
	return nil
}

// specCol is this package's stored Spec format, decoupled from the domain
// field names. Empty lists are omitted, so equal Specs encode equally.
type specCol struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	Model        string   `json:"model,omitempty"`
	ImageModel   string   `json:"image_model,omitempty"`
	Thinking     string   `json:"thinking,omitempty"`
	Mode         string   `json:"mode"`
	ToolGroups   []string `json:"tool_groups,omitempty"`
	Skills       []string `json:"skills,omitempty"`
	// MemorySections is absent in a row an older server wrote, and such a
	// server drops it on its next save of the row.
	MemorySections []string `json:"memory_sections,omitempty"`
	EnvPolicy      string   `json:"env_policy,omitempty"`
	DefaultLockEnv bool     `json:"default_lock_env,omitempty"`
}

func encodeSpec(s domain.Spec) (string, error) {
	c := specCol{Name: s.Name, Description: s.Description, Instructions: s.Instructions,
		Model: string(s.Model), ImageModel: string(s.ImageModel), Thinking: string(s.Thinking), Mode: string(s.Mode), ToolGroups: s.ToolGroups,
		MemorySections: s.MemorySections, EnvPolicy: s.EnvPolicy, DefaultLockEnv: s.EffectiveDefaultLockEnv()}
	for _, n := range s.Skills {
		c.Skills = append(c.Skills, string(n))
	}
	b, err := json.Marshal(c)
	return string(b), err
}

func decodeSpec(text string) (domain.Spec, error) {
	var c specCol
	if err := json.Unmarshal([]byte(text), &c); err != nil {
		return domain.Spec{}, fmt.Errorf("agent: stored spec: %w", err)
	}
	s := domain.Spec{Name: c.Name, Description: c.Description, Instructions: c.Instructions,
		Model: domain.CatalogModelID(c.Model), ImageModel: domain.CatalogModelID(c.ImageModel),
		Thinking: kernel.ThinkingLevel(c.Thinking),
		Mode:     domain.Mode(c.Mode), ToolGroups: c.ToolGroups, MemorySections: c.MemorySections,
		EnvPolicy: c.EnvPolicy, DefaultLockEnv: c.DefaultLockEnv || c.EnvPolicy == domain.EnvPolicyIsolated}
	for _, n := range c.Skills {
		s.Skills = append(s.Skills, domain.SkillName(n))
	}
	return s, nil
}
