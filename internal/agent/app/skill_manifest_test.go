package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
)

// SKILL.md parses leniently (old ParseSkillMD, ValidateSkill): only a
// missing front matter, name or description fails; a name off the naming
// rule loads.
func TestParseSkill(t *testing.T) {
	cases := []struct {
		name    string
		content string
		skill   domain.SkillName
		desc    string
		body    string
		want    error
	}{
		{"plain", "---\nname: pdf\ndescription: Read PDFs: tables too\n---\n# Use\nstep", "pdf", "Read PDFs: tables too", "# Use\nstep", nil},
		{"quoted crlf bom", "\uFEFF---\r\nname: \"pdf\"\r\ndescription: 'Quoted'\r\n---\r\nbody", "pdf", "Quoted", "body", nil},
		{"folded block", "---\nname: pdf\ndescription: >\n  line one\n  line two\nlicense: MIT\n---\n", "pdf", "line one line two\n", "", nil},
		{"literal block", "---\nname: pdf\ndescription: |\n  a\n  b\n---\nx", "pdf", "a\nb\n", "x", nil},
		{"nested ignored", "---\nname: pdf\nmetadata:\n  name: other\ndescription: d\n---\n", "pdf", "d", "", nil},
		{"unknown keys ignored", "---\nname: pdf\ndescription: d\ntags: [a, b]\nextra:\n  k: v\nversion: 1.2\n---\n", "pdf", "d", "", nil},
		{"name off the rule", "---\nname: PDF Tools\ndescription: d\n---\n", "PDF Tools", "d", "", nil},
		{"no front matter", "name: pdf\n", "", "", "", domain.ErrSkillManifest},
		{"unterminated", "---\nname: pdf\ndescription: d\n", "", "", "", domain.ErrSkillManifest},
		{"no description", "---\nname: pdf\n---\n", "", "", "", domain.ErrSkillManifest},
		{"no name", "---\ndescription: d\n---\n", "", "", "", domain.ErrSkillManifest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := app.ParseSkill(domain.SourceUser, []byte(c.content))
			if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
				t.Fatalf("app.ParseSkill = %v, want %v", err, c.want)
			}
			if err != nil {
				return
			}
			sum := sha256.Sum256([]byte(c.content))
			want := domain.Skill{Name: c.skill, Description: c.desc, Source: domain.SourceUser, Hash: domain.ContentHash(hex.EncodeToString(sum[:])), Body: c.body}
			if s != want {
				t.Fatalf("app.ParseSkill = %+v, want %+v", s, want)
			}
		})
	}
}

// metadata disable-model-invocation: true marks a skill hidden from the
// model; any other value leaves it shown (old SkillRegistry.CatalogFor).
func TestSkillNoModelInvocation(t *testing.T) {
	for value, want := range map[string]bool{"true": true, "\"true\"": true, "false": false, "yes": false} {
		s, err := app.ParseSkill(domain.SourceGlobal, []byte("---\nname: x\ndescription: d\nmetadata:\n  disable-model-invocation: "+value+"\n---\n"))
		if err != nil || s.NoModelInvocation != want {
			t.Fatalf("%s: %+v %v, want %v", value, s, err, want)
		}
	}
}

// The soft rules warn and never fail (old ValidateSkill): name length,
// pattern, consecutive hyphens, directory mismatch, description,
// compatibility and body length.
func TestSkillWarnings(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct {
		name, dir, manifest string
		want                []string
	}{
		{"clean", "pdf", "name: pdf\ndescription: d", nil},
		{"long name", long(65), "name: " + long(65) + "\ndescription: d", []string{"exceeds 64"}},
		{"pattern", "PDF", "name: PDF\ndescription: d", []string{"required pattern"}},
		{"edge hyphen", "-pdf", "name: -pdf\ndescription: d", []string{"required pattern"}},
		{"double hyphen", "a--b", "name: a--b\ndescription: d", []string{"consecutive hyphens"}},
		{"directory", "docs", "name: pdf\ndescription: d", []string{"does not match directory"}},
		{"description", "pdf", "name: pdf\ndescription: " + long(1025), []string{"description exceeds"}},
		{"compatibility", "pdf", "name: pdf\ndescription: d\ncompatibility: " + long(501), []string{"compatibility exceeds"}},
	}
	for _, c := range cases {
		content := []byte("---\n" + c.manifest + "\n---\nbody")
		s, err := app.ParseSkill(domain.SourceGlobal, content)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := app.SkillWarnings(c.dir, s, content)
		if len(got) != len(c.want) {
			t.Fatalf("%s: warnings %v, want %v", c.name, got, c.want)
		}
		for i, w := range got {
			if !errors.Is(w, domain.ErrSkillWarning) || !strings.Contains(w.Error(), c.want[i]) {
				t.Fatalf("%s: warning %v, want %q", c.name, w, c.want[i])
			}
		}
	}
}

// YAML comments, quoted scalar escapes, bare colons, block and indented
// multi-line scalars, and both flow and block metadata mappings parse with
// standard YAML semantics.
func TestParseSkillFrontMatterSemantics(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		wantName domain.SkillName
		wantDesc string
		wantBody string
		wantHide bool
		wantLic  string
		wantComp string
		wantMeta map[string]string
	}{
		{
			name:     "inline comments and flow metadata hide skill",
			content:  "---\nname: pdf # a normal YAML comment\ndescription: \"A PDF helper\" # trailing comment\nmetadata: { disable-model-invocation: \"true\", k: \"a, b: c #1\" } # comment\n---\nbody",
			wantName: "pdf",
			wantDesc: "A PDF helper",
			wantBody: "body",
			wantHide: true,
			wantMeta: map[string]string{"disable-model-invocation": "true", "k": "a, b: c #1"},
		},
		{
			name:     "hash without preceding whitespace kept",
			content:  "---\nname: csharp\ndescription: C# docs at https://example.com/ref#sec\t# trailing tab comment\nlicense: # empty value\ncompatibility: 'v1 #2' # comment\n---\ngo",
			wantName: "csharp",
			wantDesc: "C# docs at https://example.com/ref#sec",
			wantBody: "go",
			wantComp: "v1 #2",
		},
		{
			name:     "double and single quote escapes and quoted keys",
			content:  "---\n\"name\": \"esc\"\n'description': \"a\\\\b\\\"c\\nd\\re\\tf\\u2713\\x41\\U0001F4C4\"\nlicense: 'it''s ready'\n---\nx",
			wantName: "esc",
			wantDesc: "a\\b\"c\nd\re\tf\u2713A\U0001F4C4",
			wantBody: "x",
			wantLic:  "it's ready",
		},
		{
			name:     "multiline flow metadata with comments and trailing comma",
			content:  "---\nname: ops\ndescription: Read PDFs: tables: fast\nmetadata: { # open\n  # inner comment\n  'disable-model-invocation': 'true', # inline\n  lang: C# # lang comment\n  ,\n} # close\n---\nrun",
			wantName: "ops",
			wantDesc: "Read PDFs: tables: fast",
			wantBody: "run",
			wantHide: true,
			wantMeta: map[string]string{"disable-model-invocation": "true", "lang": "C#"},
		},
		{
			name:     "block metadata with comments blank lines and quotes",
			content:  "--- # start\nname: hidden\ndescription: d\nmetadata: # block map\n\n  # skip me\n  disable-model-invocation: true # hide\n  \"a:b\": 'it''s #2' # pair\nlicense: Apache-2.0 # spdx\n--- # end\nbody",
			wantName: "hidden",
			wantDesc: "d",
			wantBody: "body",
			wantHide: true,
			wantLic:  "Apache-2.0",
			wantMeta: map[string]string{"disable-model-invocation": "true", "a:b": "it's #2"},
		},
		{
			name:     "literal keep and indented fence inside block scalar",
			content:  "---\nname: lit\ndescription: |+ # keep newline\n  first\n  ---\n  second\n\nlicense: MIT\n---\nafter",
			wantName: "lit",
			wantDesc: "first\n---\nsecond\n\n",
			wantBody: "after",
			wantLic:  "MIT",
		},
		{
			name:     "folded strip and keep block headers",
			content:  "---\nname: fold\ndescription: >- # strip\n  para one\n  continues\n\n  para two\ncompatibility: >+\n  unix\n---\nb",
			wantName: "fold",
			wantDesc: "para one continues\npara two",
			wantBody: "b",
			wantComp: "unix\n",
		},
		{
			name:     "indented multiline plain and quoted scalars",
			content:  "---\nname:\n  'indented-name' # comment\ndescription: # header comment\n  # comment line\n  line one\n  line two # c2\nmetadata: {}\n---\nbody",
			wantName: "indented-name",
			wantMeta: map[string]string{},
			wantDesc: "line one line two",
			wantBody: "body",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := []byte(c.content)
			s, err := app.ParseSkill(domain.SourceGlobal, raw)
			if err != nil {
				t.Fatalf("app.ParseSkill = %v", err)
			}
			if s.Name != c.wantName || s.Description != c.wantDesc || s.Body != c.wantBody || s.NoModelInvocation != c.wantHide {
				t.Fatalf("app.ParseSkill = %+v", s)
			}
			if got := app.SkillManifestName(raw); got != c.wantName {
				t.Fatalf("app.SkillManifestName = %q, want %q", got, c.wantName)
			}
			m, err := app.ParseSkillManifest(raw)
			if err != nil {
				t.Fatalf("app.ParseSkillManifest = %v", err)
			}
			wantManifest := app.SkillManifest{License: c.wantLic, Compatibility: c.wantComp, Metadata: c.wantMeta}
			if !reflect.DeepEqual(m, wantManifest) {
				t.Fatalf("app.ParseSkillManifest = %+v, want %+v", m, wantManifest)
			}
		})
	}
}

func TestSkillMultilineScalars(t *testing.T) {
	for _, description := range []string{"first\n  second", "\"first\n  second\""} {
		skill, err := app.ParseSkill(domain.SourceGlobal, []byte("---\nname: x\ndescription: "+description+"\nmetadata: { empty }\n---\nbody"))
		if err != nil || skill.Description != "first second" {
			t.Fatalf("skill=%+v err=%v", skill, err)
		}
	}
}

func TestParseSkillMalformedFrontMatter(t *testing.T) {
	bad := map[string]string{
		"unclosed double quote":   "---\nname: \"pdf\ndescription: d\n---\n",
		"unclosed single quote":   "---\nname: pdf\ndescription: 'unclosed\n---\n",
		"trailing after quote":    "---\nname: \"pdf\" extra\ndescription: d\n---\n",
		"bad escape":              "---\nname: pdf\ndescription: \"\\z\"\n---\n",
		"short unicode escape":    "---\nname: pdf\ndescription: \"\\u12\"\n---\n",
		"trailing backslash":      "---\nname: pdf\ndescription: \"\\\"\n---\n",
		"unclosed flow metadata":  "---\nname: pdf\ndescription: d\nmetadata: { disable-model-invocation: \"true\"\n---\n",
		"trailing after flow map": "---\nname: pdf\ndescription: d\nmetadata: { a: b } extra\n---\n",
		"flow missing comma":      "---\nname: pdf\ndescription: d\nmetadata: { a: 1 b: 2 }\n---\n",
		"flow empty key":          "---\nname: pdf\ndescription: d\nmetadata: { : 1 }\n---\n",
		"flow nested list":        "---\nname: pdf\ndescription: d\nmetadata: { a: [1] }\n---\n",
		"metadata scalar":         "---\nname: pdf\ndescription: d\nmetadata: invalid\n---\n",
		"scalar flow map":         "---\nname: pdf\ndescription: { a: b }\n---\n",
		"line without colon":      "---\nname: pdf\nbroken line\ndescription: d\n---\n",
		"colon only in comment":   "---\nname: pdf\nbroken # k: v\ndescription: d\n---\n",
		"empty key":               "---\nname: pdf\n: val\ndescription: d\n---\n",
		"unexpected indent":       "---\nname: pdf\n  orphan: 1\ndescription: d\n---\n",
		"indented closing fence":  "---\nname: pdf\ndescription: d\n  ---\n",
		"commented out required":  "---\nname: # comment\ndescription: d\n---\n",
	}
	for name, content := range bad {
		t.Run(name, func(t *testing.T) {
			raw := []byte(content)
			if _, err := app.ParseSkill(domain.SourceGlobal, raw); !errors.Is(err, domain.ErrSkillManifest) {
				t.Fatalf("app.ParseSkill = %v, want domain.ErrSkillManifest", err)
			}
		})
	}
	if got := app.SkillManifestName([]byte("---\nname: \"unclosed\n---\n")); got != "" {
		t.Fatalf("app.SkillManifestName on malformed = %q, want empty", got)
	}
}

func TestParseSkillRejectsYAMLAliasBomb(t *testing.T) {
	bomb := "---\nname: bomb\ndescription: d\n" +
		"a: &a [\"x\", \"x\", \"x\", \"x\", \"x\", \"x\", \"x\", \"x\", \"x\", \"x\"]\n" +
		"b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]\n" +
		"c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]\n" +
		"d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]\n" +
		"---\nbody\n"
	if _, err := app.ParseSkill(domain.SourceUser, []byte(bomb)); !errors.Is(err, domain.ErrSkillManifest) {
		t.Fatalf("YAML alias bomb = %v, want domain.ErrSkillManifest", err)
	}
}
