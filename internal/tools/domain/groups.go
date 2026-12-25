package domain

import (
	"slices"

	"github.com/mochyai/mochy/internal/tool"
)

// Groups returns the distinct groups of the registered tools in name
// order, leaving out tool.GroupSkills, which a run gets by naming skills.
func (r *Registry[I]) Groups() []string {
	var out []string
	for _, e := range r.All() {
		if e.Traits.Group != tool.GroupSkills && !slices.Contains(out, e.Traits.Group) {
			out = append(out, e.Traits.Group)
		}
	}
	slices.Sort(out)
	return out
}
