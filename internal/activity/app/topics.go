package app

import "slices"

// MaxTopicPaths bounds how many distinct paths one topic carries before
// collapsing to an unscoped whole-topic invalidation.
const MaxTopicPaths = 32

// MergeTopicScopes merges incoming preference topics and optional path scopes
// into dst without aliasing caller maps or slices. PrefTopicAll collapses to
// {"*": nil}; combining a scoped topic with an unscoped one (nil slice) or
// exceeding MaxTopicPaths collapses that topic to nil (whole-topic).
func MergeTopicScopes(dst, add map[string][]string) map[string][]string {
	if len(add) == 0 {
		return dst
	}
	if _, all := dst[PrefTopicAll]; all {
		return map[string][]string{PrefTopicAll: nil}
	}
	if _, all := add[PrefTopicAll]; all {
		return map[string][]string{PrefTopicAll: nil}
	}
	out := make(map[string][]string, len(dst)+len(add))
	for topic, paths := range dst {
		out[topic] = normalizeTopicPaths(paths)
	}
	for topic, incoming := range add {
		norm := normalizeTopicPaths(incoming)
		existing, exists := out[topic]
		if !exists {
			out[topic] = norm
			continue
		}
		if existing == nil || norm == nil {
			out[topic] = nil
			continue
		}
		combined := make([]string, 0, len(existing)+len(norm))
		combined = append(combined, existing...)
		combined = append(combined, norm...)
		out[topic] = normalizeTopicPaths(combined)
	}
	return out
}

func normalizeTopicPaths(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if p != "" {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 || len(out) > MaxTopicPaths {
		return nil
	}
	return out
}
