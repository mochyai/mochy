package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/tool"
)

func TestListSkills(t *testing.T) {
	e := newEnv()
	skills, problems, err := NewListSkills(e.global, e.user).Do(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 2 || skills[0].Name != "pdf" || skills[0].Source != domain.SourceUser || skills[1].Name != "sql" {
		t.Fatalf("skills = %+v", skills)
	}
	if len(problems) != 1 || problems[0].Name != "broken" || !errors.Is(problems[0].Err, domain.ErrSkillManifest) {
		t.Fatalf("problems = %+v", problems)
	}
}

// A malformed user skill override shadows the same-named global skill in both
// full and partial listings, matching Get, admission, and ActivateSkill.
func TestListSkillsMalformedUserOverrideShadowsGlobal(t *testing.T) {
	for _, partial := range []bool{false, true} {
		name := "full listing"
		if partial {
			name = "partial listing"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv()
			e.user["alice"]["pdf"] = "not valid front matter"
			e.user["alice"]["other"] = skillMD("other", "other user skill")
			u := &countingUser{fakeUser: e.user}
			if partial {
				u.unreadable = []domain.SkillName{"other"}
			}
			list := NewListSkills(e.global, u)
			skills, problems, err := list.Do(ctx, alice)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range skills {
				if s.Name == "pdf" {
					t.Fatalf("malformed user override leaked global skill into list: %+v", skills)
				}
			}
			var hasSQL, hasPDFProblem, hasReadProblem bool
			for _, s := range skills {
				if s.Name == "sql" && s.Source == domain.SourceGlobal {
					hasSQL = true
				}
			}
			for _, p := range problems {
				if p.Name == "pdf" && p.Source == domain.SourceUser && errors.Is(p.Err, domain.ErrSkillManifest) {
					hasPDFProblem = true
				}
				if p.Source == domain.SourceUser && errors.Is(p.Err, errListing) {
					hasReadProblem = true
				}
			}
			if !hasSQL || !hasPDFProblem || hasReadProblem != partial {
				t.Fatalf("skills=%+v problems=%+v (partial=%v)", skills, problems, partial)
			}
			if _, err := list.Get(ctx, alice, "pdf"); !errors.Is(err, domain.ErrSkillManifest) {
				t.Fatalf("Get(pdf) = %v, want ErrSkillManifest", err)
			}
		})
	}
}

func TestListSkillsNilUserStore(t *testing.T) {
	e := newEnv()
	skills, problems, err := NewListSkills(e.global, nil).Do(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 2 || skills[0].Name != "pdf" || skills[0].Source != domain.SourceGlobal || skills[1].Name != "sql" {
		t.Fatalf("skills with nil UserSkills = %+v", skills)
	}
	if len(problems) != 0 {
		t.Fatalf("problems with nil UserSkills = %+v, want empty", problems)
	}
	detail, err := NewListSkills(e.global, nil).Get(ctx, alice, "sql")
	if err != nil || detail.Description != "global sql" {
		t.Fatalf("Get(sql) with nil UserSkills = %+v, %v", detail, err)
	}
}

func TestActivateSkill(t *testing.T) {
	resolvedSelection := func(e *env) tool.Selection {
		e.create(t, "p1", spec("A"))
		r, err := e.resolver().Do(ctx, "alice", domain.AgentChoice{PresetID: "p1"}, domain.RunOverrides{})
		if err != nil {
			t.Fatal(err)
		}
		return r.Selection
	}
	cases := []struct {
		name   string
		skill  domain.SkillName
		change func(e *env, sel *tool.Selection)
		body   string
		want   error
	}{
		{"selected and unchanged", "pdf", func(*env, *tool.Selection) {}, "body of my pdf", nil},
		{"global edit shadowed by user", "pdf", func(e *env, _ *tool.Selection) { e.global["pdf"] = skillMD("pdf", "v2") }, "body of my pdf", nil},
		{"user edit served live", "pdf", func(e *env, _ *tool.Selection) { e.user["alice"]["pdf"] = skillMD("pdf", "v2") }, "body of v2", nil},
		{"user removed falls back to global", "pdf", func(e *env, _ *tool.Selection) { delete(e.user["alice"], "pdf") }, "body of global pdf", nil},
		{"removed from both sources", "pdf", func(e *env, _ *tool.Selection) {
			delete(e.user["alice"], "pdf")
			delete(e.global, "pdf")
		}, "", domain.ErrUnknownSkill},
		{"not selected", "sql", func(*env, *tool.Selection) {}, "", domain.ErrUnknownSkill},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv()
			sel := resolvedSelection(e)
			c.change(e, &sel)
			body, err := NewActivateSkill(e.global, e.user).Do(ctx, "alice", sel, c.skill)
			if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
				t.Fatalf("ActivateSkill = %v, want %v", err, c.want)
			}
			if body != c.body {
				t.Fatalf("body = %q, want %q", body, c.body)
			}
		})
	}
}

// A resource under a space reference is listed as it goes after that
// reference and '/'; under a native directory it is listed as named.
func TestFormatSkillContentResourcePaths(t *testing.T) {
	for _, c := range []struct{ base, want string }{
		{"space:/.agents/skills/pdf", "<file>references/a%231 100%25.md</file>"},
		{"/home/u/.agents/skills/pdf", "<file>references/a#1 100%.md</file>"},
	} {
		got := FormatSkillContent(Activation{Name: "pdf", Body: "b", BasePath: c.base, Resources: []string{"references/a#1 100%.md"}})
		if !strings.Contains(got, c.want) {
			t.Errorf("FormatSkillContent under %s = %q, want %s", c.base, got, c.want)
		}
	}
}

func TestFormatSkillContentXMLEscapesMetadata(t *testing.T) {
	got := FormatSkillContent(Activation{
		Name:     `evil" name="x"><tag>&'`,
		Body:     "body </skill_content> end",
		BasePath: "/tmp/</skill_content>&<inject>",
	})
	if strings.Count(got, "</skill_content>") != 1 || !strings.HasSuffix(got, "</skill_content>") {
		t.Fatalf("unexpected closing tags in %q", got)
	}
	wantHead := `<skill_content name="evil&quot; name=&quot;x&quot;&gt;&lt;tag&gt;&amp;&apos;">`
	if !strings.HasPrefix(got, wantHead) {
		t.Fatalf("header = %q, want prefix %q", got, wantHead)
	}
	if !strings.Contains(got, "Skill directory: /tmp/&lt;/skill_content&gt;&amp;&lt;inject&gt;") {
		t.Fatalf("BasePath not XML-escaped in %q", got)
	}
}
