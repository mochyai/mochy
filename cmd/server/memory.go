package main

import (
	"slices"

	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
)

// memoriesSection is the memories block of the deploy config. Other holds
// every key that is not a setting, retired ones included, so an old config
// still loads; each is reported, never fatal.
type memoriesSection struct {
	Enabled            *bool   `yaml:"enabled"`
	GenerateMemories   *bool   `yaml:"generate_memories"`
	UseMemories        *bool   `yaml:"use_memories"`
	MaxRolloutAgeDays  *int    `yaml:"max_rollout_age_days"`
	ExtractModel       *string `yaml:"extract_model"`
	ConsolidationModel *string `yaml:"consolidation_model"`
	DrainFreeze        *bool   `yaml:"drain_freeze"`

	Other map[string]any `yaml:",inline"`
}

// memoryOf is the memories block of f over the defaults, with its bounds
// applied; no file is memory off.
func memoryOf(f *deployFile) memorydomain.Config {
	cfg := memorydomain.DefaultConfig()
	if f == nil {
		return cfg
	}
	m := f.Memories
	set(&cfg.Enabled, m.Enabled)
	set(&cfg.GenerateMemories, m.GenerateMemories)
	set(&cfg.UseMemories, m.UseMemories)
	set(&cfg.MaxRolloutAgeDays, m.MaxRolloutAgeDays)
	set(&cfg.ExtractModel, m.ExtractModel)
	set(&cfg.ConsolidationModel, m.ConsolidationModel)
	set(&cfg.DrainFreeze, m.DrainFreeze)
	cfg.Normalize()
	return cfg
}

// memoryWarnings names each key of the memories block that is not a
// setting, in order; a key set to null says nothing.
func memoryWarnings(f *deployFile) []string {
	var out []string
	for k, v := range f.Memories.Other {
		if v != nil {
			out = append(out, "memories."+k+" is not a setting; ignored")
		}
	}
	slices.Sort(out)
	return out
}

func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}
