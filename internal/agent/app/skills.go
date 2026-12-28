package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
)

// SkillProblem is a skill file that did not parse, shown next to the list.
type SkillProblem struct {
	Name   domain.SkillName
	Source domain.SkillSource
	Err    error
}

// ListSkills lists the skills an owner can see, user shadowing global.
type ListSkills struct {
	global GlobalSkills
	user   UserSkills
}

func NewListSkills(g GlobalSkills, u UserSkills) *ListSkills {
	return &ListSkills{global: g, user: u}
}

// Do never fails on the user listing: when it does, in whole or in part,
// what could be read is returned with the failure as a problem of the user
// source.
func (u *ListSkills) Do(ctx context.Context, p kernel.Principal) ([]domain.Skill, []SkillProblem, error) {
	r := skillReader{global: u.global, user: u.user}
	global, problems := parseAll(r.globalFiles(), domain.SourceGlobal)
	files, err := r.userFiles(ctx, p.Owner)
	user, up := parseAll(files, domain.SourceUser)
	if len(up) > 0 {
		shadowed := make(map[domain.SkillName]bool, len(up))
		for _, p := range up {
			if p.Name != "" {
				shadowed[p.Name] = true
			}
		}
		global = slices.DeleteFunc(global, func(s domain.Skill) bool { return shadowed[s.Name] })
	}
	problems = append(problems, up...)
	if err != nil {
		slog.WarnContext(ctx, "agent: list user skills", "owner", p.Owner, "err", err)
		problems = append(problems, SkillProblem{Source: domain.SourceUser, Err: err})
	}
	return domain.MergeCatalog(global, user), problems, nil
}

func parseSkillFile(src domain.SkillSource, f SkillFile) (domain.Skill, error) {
	if f.Parsed != nil && f.Parsed.Source == src {
		return *f.Parsed, nil
	}
	return ParseSkill(src, f.Content)
}

func parseAll(files []SkillFile, src domain.SkillSource) ([]domain.Skill, []SkillProblem) {
	var ok []domain.Skill
	var bad []SkillProblem
	for _, f := range files {
		s, err := parseSkillFile(src, f)
		if err != nil {
			bad = append(bad, SkillProblem{Name: f.Name, Source: src, Err: err})
			continue
		}
		ok = append(ok, s)
	}
	return ok, bad
}

// skillReader reads skills from either source, treating nil sources as empty.
type skillReader struct {
	global GlobalSkills
	user   UserSkills
}

func (r skillReader) globalFiles() []SkillFile {
	if r.global == nil {
		return nil
	}
	return r.global.List()
}

func (r skillReader) userFiles(ctx context.Context, owner kernel.OwnerID) ([]SkillFile, error) {
	if r.user == nil {
		return nil, nil
	}
	return r.user.List(ctx, owner)
}

// files is src's listing for owner.
func (r skillReader) files(ctx context.Context, owner kernel.OwnerID, src domain.SkillSource) ([]SkillFile, error) {
	if src == domain.SourceGlobal {
		return r.globalFiles(), nil
	}
	return r.userFiles(ctx, owner)
}

// find is the file of the skill named name in files, its declared name.
func find(files []SkillFile, name domain.SkillName) (SkillFile, bool) {
	i := slices.IndexFunc(files, func(f SkillFile) bool { return f.Name == name })
	if i < 0 {
		return SkillFile{}, false
	}
	return files[i], true
}

// file is the current file of src's skill name; ok is false when src has
// none. A listing error is returned only when name was not read.
func (r skillReader) file(ctx context.Context, owner kernel.OwnerID, src domain.SkillSource, name domain.SkillName) (SkillFile, bool, error) {
	files, err := r.files(ctx, owner, src)
	if err != nil && ctx.Err() != nil {
		return SkillFile{}, false, err
	}
	f, ok := find(files, name)
	if !ok {
		return SkillFile{}, false, err
	}
	if err != nil {
		slog.WarnContext(ctx, "agent: list user skills", "owner", owner, "err", err)
	}
	return f, true, nil
}

// catalogOf parses only the named skills, a user one shadowing a global
// one, from one listing of each source. A user listing that fails, in whole
// or in part, falls back to global skills and surfaces only when a
// requested skill is absent from both.
func (r skillReader) catalogOf(ctx context.Context, owner kernel.OwnerID, names []domain.SkillName) ([]domain.Skill, error) {
	skills, _, err := r.readSelected(ctx, owner, names, false)
	return skills, err
}

// liveCatalogOf is catalogOf for round-boundary live reconciliation: a
// temporarily broken manifest in a skill file is logged and omitted rather
// than aborting the active run, and any readable skills are returned
// alongside the unresolved names and store error when reading user skills
// partially or wholly fails.
func (r skillReader) liveCatalogOf(ctx context.Context, owner kernel.OwnerID, names []domain.SkillName) ([]domain.Skill, []domain.SkillName, error) {
	return r.readSelected(ctx, owner, names, true)
}

func (r skillReader) readSelected(ctx context.Context, owner kernel.OwnerID, names []domain.SkillName, skipBroken bool) ([]domain.Skill, []domain.SkillName, error) {
	if len(names) == 0 {
		return nil, nil, nil
	}
	user, userErr := r.userFiles(ctx, owner)
	if userErr != nil {
		if ctx.Err() != nil {
			return nil, nil, userErr
		}
		slog.WarnContext(ctx, "agent: list user skills", "owner", owner, "err", userErr)
	}
	global := r.globalFiles()
	var out []domain.Skill
	var unresolved []domain.SkillName
	for _, n := range names {
		f, ok := find(user, n)
		src := domain.SourceUser
		if !ok {
			f, ok = find(global, n)
			src = domain.SourceGlobal
		}
		if !ok {
			if userErr != nil {
				if !skipBroken {
					return nil, nil, userErr
				}
				unresolved = append(unresolved, n)
			}
			continue
		}
		s, err := parseSkillFile(src, f)
		if err != nil {
			if skipBroken {
				slog.WarnContext(ctx, "agent: skip invalid skill", "owner", owner, "skill", n, "source", src, "err", err)
				continue
			}
			return nil, nil, err
		}
		out = append(out, s)
	}
	if len(unresolved) > 0 {
		return domain.MergeCatalog(nil, out), unresolved, userErr
	}
	return domain.MergeCatalog(nil, out), nil, nil
}

// Activation is what activating a skill gives the model: its body, and
// where its directory and resource files are.
type Activation struct {
	Name      domain.SkillName
	Body      string
	BasePath  string
	Resources []string
}

// FormatSkillContent wraps an activated skill for the model. Skill metadata
// (name, directory path, resource paths) is XML-escaped and literal closing
// tags in the body are escaped so content cannot break out of the block.
func FormatSkillContent(a Activation) string {
	var b strings.Builder
	b.WriteString(`<skill_content name="`)
	b.WriteString(xmlAttrEscape(string(a.Name)))
	b.WriteString("\">\n")
	b.WriteString(strings.ReplaceAll(a.Body, "</skill_content>", "&lt;/skill_content&gt;"))
	if a.BasePath != "" {
		b.WriteString("\n\nSkill directory: " + xmlEscape(a.BasePath))
		b.WriteString("\nRelative paths in this skill are relative to the skill directory.")
	}
	if len(a.Resources) > 0 {
		// Under a space reference the model appends a resource after '/', so
		// it is listed escaped as that reference's path.
		rel := func(r string) string { return r }
		if p, err := resourceuri.Parse(a.BasePath); err == nil && p.Kind == resourceuri.KindSpace {
			rel = resourceuri.EscapeSpacePath
		}
		b.WriteString("\n\n<skill_resources>\n")
		for _, r := range a.Resources {
			b.WriteString("  <file>" + xmlEscape(rel(r)) + "</file>\n")
		}
		b.WriteString("</skill_resources>")
	}
	b.WriteString("\n</skill_content>")
	return b.String()
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func xmlAttrEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

// ActivateSkill loads the live instructions and resources of a skill in the
// run's selected allowlist (sel.Skills).
type ActivateSkill struct{ skills skillReader }

func NewActivateSkill(g GlobalSkills, u UserSkills) *ActivateSkill {
	return &ActivateSkill{skills: skillReader{g, u}}
}

func (u *ActivateSkill) Do(ctx context.Context, owner kernel.OwnerID, sel tool.Selection, name domain.SkillName) (string, error) {
	a, err := u.Load(ctx, owner, sel, name)
	return a.Body, err
}

// Load validates name is in sel.Skills and reads its live body, directory,
// and resource files (user shadowing global). NoModelInvocation controls
// discoverability in the model-visible catalog (LiveCatalog.ListSkills);
// selected skills remain activatable by name.
func (u *ActivateSkill) Load(ctx context.Context, owner kernel.OwnerID, sel tool.Selection, name domain.SkillName) (Activation, error) {
	if !slices.Contains(sel.Skills, string(name)) {
		return Activation{}, fmt.Errorf("%w: %q is not selected", domain.ErrUnknownSkill, name)
	}
	var userErr error
	for _, src := range []domain.SkillSource{domain.SourceUser, domain.SourceGlobal} {
		f, ok, err := u.skills.file(ctx, owner, src, name)
		if err != nil {
			if src == domain.SourceUser && ctx.Err() == nil {
				slog.WarnContext(ctx, "agent: list user skills", "owner", owner, "err", err)
				userErr = err
				continue
			}
			return Activation{}, err
		}
		if !ok {
			continue
		}
		s, err := parseSkillFile(src, f)
		if err != nil {
			return Activation{}, err
		}
		return Activation{
			Name:      name,
			Body:      s.Body,
			BasePath:  f.BasePath,
			Resources: f.ResolveResources(),
		}, nil
	}
	if userErr != nil {
		return Activation{}, userErr
	}
	return Activation{}, fmt.Errorf("%w: %q", domain.ErrUnknownSkill, name)
}

// SkillDetail is the Tier 2 skill detail returned for inspection.
type SkillDetail struct {
	Name          domain.SkillName
	Description   string
	Instruction   string
	BasePath      string
	License       string
	Compatibility string
	Metadata      map[string]string
	AllowedTools  []string
	Resources     []string
}

// Get is the detail of the skill name the owner sees, user shadowing
// global; ErrUnknownSkill when none is found.
func (u *ListSkills) Get(ctx context.Context, p kernel.Principal, name domain.SkillName) (SkillDetail, error) {
	r := skillReader{u.global, u.user}
	var userErr error
	for _, src := range []domain.SkillSource{domain.SourceUser, domain.SourceGlobal} {
		f, ok, err := r.file(ctx, p.Owner, src, name)
		if err != nil {
			if src == domain.SourceUser && ctx.Err() == nil {
				slog.WarnContext(ctx, "agent: list user skills", "owner", p.Owner, "err", err)
				userErr = err
				continue
			}
			return SkillDetail{}, err
		}
		if !ok {
			continue
		}
		s, err := parseSkillFile(src, f)
		if err != nil {
			return SkillDetail{}, err
		}
		m, err := ParseSkillManifest(f.Content)
		if err != nil {
			return SkillDetail{}, err
		}
		return SkillDetail{Name: name, Description: s.Description, Instruction: s.Body, BasePath: f.BasePath,
			License: m.License, Compatibility: m.Compatibility, Metadata: m.Metadata,
			AllowedTools: domain.ParseAllowedTools(s.AllowedTools), Resources: f.ResolveResources()}, nil
	}
	if userErr != nil {
		return SkillDetail{}, userErr
	}
	return SkillDetail{}, fmt.Errorf("%w: %q", domain.ErrUnknownSkill, name)
}
