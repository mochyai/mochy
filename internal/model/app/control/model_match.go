package control

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// MatchUpstreams only suggests keys; it neither imports presets nor changes bindings.
func (s *Catalog) MatchUpstreams(ctx context.Context, owner kernel.OwnerID, official map[string]bool, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	entries, err := s.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	return matchCatalog(entries, s.Presets(), official, ids), nil
}

func matchCatalog(entries []ModelEntry, builtins []DefaultModel, official map[string]bool, ids []string) []string {
	own, presets := domain.NewModelMatcher(), domain.NewModelMatcher()
	seen := make(map[string]bool, len(entries))
	for _, m := range entries {
		if !official[m.Key] {
			own.Add(m.Key, m.Name)
			seen[m.Key] = true
		}
	}
	for _, p := range builtins {
		if !official[p.ID] && !seen[p.ID] {
			presets.Add(p.ID, p.Name)
		}
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		key, found := own.Match(id)
		if !found {
			key, _ = presets.Match(id)
		}
		out[i] = key
	}
	return out
}
