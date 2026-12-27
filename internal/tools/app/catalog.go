// Package app holds the tools use cases: registering the tool catalog,
// selecting each round's tool set, executing calls (Execute is the base
// toolrt.Exec), continuing background calls (AwaitCall is the base
// toolrt.AwaitFunc; AwaitBackground continues one for run's tools.await
// job, which commits how it ended), the todo reminder, and the general
// tools written once over execenv.
package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Deps are what the catalog's use cases need beyond the tools themselves.
// Clock times YieldAfter and the foreground limit; Worlds reopens worlds
// for AwaitCall. YieldAfter is the wait of a call that can go to the
// background (its Scope has YieldNow) and sets none of its own; zero keeps
// such a call in the foreground until YieldNow fires. AllowTool optionally
// restricts which registered tools an owner may use; nil allows all.
type Deps struct {
	Clock      kernel.Clock
	Worlds     Worlds
	Deferrer   execenv.Deferrer
	Resolve    *envapp.ResolveWorld
	Images     ImageStore
	YieldAfter time.Duration
	AllowTool  func(owner kernel.OwnerID, name tool.ToolName) bool
}

// Catalog is the frozen tool registry and the tools behind it. It is built
// once in main and read-only afterwards, so it is safe for concurrent use;
// the in-process calls gone to the background have their own lock.
type Catalog struct {
	reg      *domain.Registry[*schema.ToolInfo]
	tools    map[tool.ToolName]toolrt.Tool
	snaps    map[tool.ToolName]wire.ToolSnapshot
	allow    func(owner kernel.OwnerID, name tool.ToolName) bool
	clock    kernel.Clock
	worlds   Worlds
	deferrer execenv.Deferrer
	resolve  *envapp.ResolveWorld
	images   ImageStore
	yield    time.Duration
	// local are the in-process calls gone to the background (detach.go).
	local *localCalls
}

// RegisterTools registers every tool, precomputes each tool's immutable
// wire.ToolSnapshot, freezes the registry and returns the catalog. A bad name,
// a duplicate, undeclared traits or a shape that does not match the traits
// fail startup.
func RegisterTools(ctx context.Context, d Deps, tools []toolrt.Tool) (*Catalog, error) {
	c := &Catalog{
		reg:      domain.NewRegistry[*schema.ToolInfo](),
		tools:    make(map[tool.ToolName]toolrt.Tool, len(tools)),
		snaps:    make(map[tool.ToolName]wire.ToolSnapshot, len(tools)),
		allow:    d.AllowTool,
		clock:    d.Clock,
		worlds:   d.Worlds,
		deferrer: d.Deferrer,
		resolve:  d.Resolve,
		images:   d.Images,
		yield:    d.YieldAfter,
		local:    &localCalls{calls: map[kernel.ExecID]*detached{}},
	}
	for _, t := range tools {
		info, err := t.Info(ctx)
		if err != nil {
			return nil, fmt.Errorf("tools: info: %w", err)
		}
		if info == nil {
			return nil, fmt.Errorf("tools: info: %w", domain.ErrInvalidToolName)
		}
		traits := t.Traits()
		_, intent := t.(toolrt.Intent)
		if err := c.reg.Register(info.Name, info, traits, domain.ToolShape{Intent: intent}); err != nil {
			return nil, err
		}
		snap, err := toolrt.SnapshotOf(info, traits.CompatVersion)
		if err != nil {
			return nil, fmt.Errorf("tools: snapshot %s: %w", info.Name, err)
		}
		name := tool.ToolName(info.Name)
		c.tools[name] = t
		c.snaps[name] = snap
	}
	c.reg.Freeze()
	return c, nil
}

// allowed reports whether owner is permitted to use the registered tool name.
func (c *Catalog) allowed(owner kernel.OwnerID, name tool.ToolName) bool {
	return c.allow == nil || c.allow(owner, name)
}

// Select returns the precomputed immutable snapshots of the registered tools
// sel chooses and AllowTool permits for owner, in model order, together with
// their traits keyed by name. Callers must treat returned ParamsJSON as
// read-only. It never inspects execenv.World; tools whose needs a round's
// world lacks fail at call time.
func (c *Catalog) Select(owner kernel.OwnerID, sel tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits) {
	entries := domain.Select(c.reg, sel).Entries()
	snaps := make([]wire.ToolSnapshot, 0, len(entries))
	traits := make(map[string]tool.Traits, len(entries))
	for _, e := range entries {
		if !c.allowed(owner, e.Name) {
			continue
		}
		snaps = append(snaps, c.snaps[e.Name])
		traits[string(e.Name)] = e.Traits
	}
	return snaps, traits
}

// Snapshot returns the precomputed immutable snapshot of the registered tool
// named name, if present. Callers must treat ParamsJSON as read-only. It does
// not expose tool traits.
func (c *Catalog) Snapshot(name string) (wire.ToolSnapshot, bool) {
	s, ok := c.snaps[tool.ToolName(name)]
	return s, ok
}

// Traits returns the registered traits of name from the frozen registry,
// regardless of per-owner allowlists or round selections.
func (c *Catalog) Traits(name string) (tool.Traits, bool) {
	e, ok := c.reg.Lookup(name)
	if !ok {
		return tool.Traits{}, false
	}
	return e.Traits, true
}

// ToolEntry is a registered tool as GET /tools lists it.
type ToolEntry struct {
	Name  string     `json:"name"`
	Desc  string     `json:"desc"`
	Group string     `json:"group"`
	Modes []string   `json:"modes,omitempty"`
	Needs tool.Needs `json:"needs"`
}

// ListTools returns every registered tool in name order.
func (c *Catalog) ListTools() []ToolEntry {
	all := c.reg.All()
	out := make([]ToolEntry, 0, len(all))
	for _, e := range all {
		out = append(out, ToolEntry{
			Name: string(e.Name), Desc: e.Info.Desc, Group: e.Traits.Group,
			Modes: e.Traits.Modes, Needs: e.Traits.Needs,
		})
	}
	return out
}

// Groups returns the tool groups this process registered, in name order:
// what "every tool" means for the agent defaults. The skill group is not
// one, since a run gets it by naming skills.
func (c *Catalog) Groups() []string { return c.reg.Groups() }

// KnownGroups reports the first of groups that no registered tool belongs
// to. An old group name (tool.GroupAliases) is known when any group it
// stands for is registered, or when it was retired and stands for none.
func (c *Catalog) KnownGroups(groups []string) error {
	known := map[string]bool{}
	for _, e := range c.reg.All() {
		known[e.Traits.Group] = true
	}
	for _, g := range groups {
		if xs, alias := tool.GroupAliases[g]; alias && len(xs) == 0 {
			continue
		}
		// Legacy "s3" selects the space-capable subset of GroupFS when cloud
		// space tools are registered (omitted on Desktop with DisableCloudSpace).
		if g == domain.GroupS3 {
			if _, ok := c.tools[domain.ToolFileInfo]; ok {
				continue
			}
		}
		if !slices.ContainsFunc(tool.ExpandGroups([]string{g}), func(x string) bool { return known[x] }) {
			return fmt.Errorf("%w: %s", domain.ErrUnknownToolGroup, g)
		}
	}
	return nil
}
