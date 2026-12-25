package domain

import (
	"slices"

	"github.com/mochyai/mochy/internal/tool"
)

// GroupAliases maps the old system's tool group names to the native groups they
// became; the canonical table lives in internal/tool.
var GroupAliases = tool.GroupAliases

// ExpandGroups is groups with each alias replaced by its native groups, in
// order and without repeats.
func ExpandGroups(groups []string) []string {
	return tool.ExpandGroups(groups)
}

// SwitchableGroups collapses registered or configured tool groups onto the
// switchable group names presented in the UI.
func SwitchableGroups(groups, client []string) []string {
	return tool.SwitchableGroups(groups, client)
}

// Groups returns the distinct groups of the registered tools in name
// order, leaving out GroupSkills, which a run gets by naming skills.
func (r *Registry[I]) Groups() []string {
	var out []string
	for _, e := range r.All() {
		if e.Traits.Group != GroupSkills && !slices.Contains(out, e.Traits.Group) {
			out = append(out, e.Traits.Group)
		}
	}
	slices.Sort(out)
	return out
}
