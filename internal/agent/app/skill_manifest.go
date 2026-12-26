package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/agent/domain"
	"gopkg.in/yaml.v3"
)

const (
	maxYAMLDepth = 16
	maxYAMLNodes = 4096
)

// SkillManifest holds the optional display fields of a SKILL.md.
type SkillManifest struct {
	License, Compatibility string
	Metadata               map[string]string
}

// ParseSkill decodes a SKILL.md and builds the skill from it.
func ParseSkill(src domain.SkillSource, content []byte) (domain.Skill, error) {
	f, body, err := parseFrontMatter(content)
	if err != nil {
		return domain.Skill{}, err
	}
	return domain.NewSkill(src, content, f, body)
}

// SkillManifestName is the name the front matter declares, empty when the
// content has no readable front matter or no name.
func SkillManifestName(content []byte) domain.SkillName {
	f, _, err := parseFrontMatter(content)
	if err != nil {
		return ""
	}
	return domain.SkillName(f.Name)
}

// ParseSkillManifest reads the manifest fields ParseSkill does not keep.
func ParseSkillManifest(content []byte) (SkillManifest, error) {
	f, _, err := parseFrontMatter(content)
	return SkillManifest{License: f.License, Compatibility: f.Compatibility, Metadata: f.Metadata}, err
}

// SkillWarnings lists the soft rules the skill parsed from content breaks.
func SkillWarnings(dir string, s domain.Skill, content []byte) []error {
	f, body, err := parseFrontMatter(content)
	if err != nil {
		return []error{fmt.Errorf("%w: %w", domain.ErrSkillWarning, err)}
	}
	return domain.SkillWarnings(dir, s, f, body)
}

// parseFrontMatter splits a SKILL.md into its decoded front matter and body.
// Keys the skill does not use are ignored; a fence line is "---" with an
// optional trailing comment.
func parseFrontMatter(content []byte) (domain.SkillFront, string, error) {
	fail := func(err error) (domain.SkillFront, string, error) {
		return domain.SkillFront{}, "", fmt.Errorf("%w: %w", domain.ErrSkillManifest, err)
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(content), "\uFEFF"), "\r\n", "\n")
	lines := strings.Split(strings.TrimLeft(text, " \t\n"), "\n")
	fence := func(line string) bool {
		rest, ok := strings.CutPrefix(line, "---")
		rest = strings.TrimLeft(rest, " \t")
		return ok && (rest == "" || strings.HasPrefix(rest, "#"))
	}
	if !fence(lines[0]) {
		return fail(fmt.Errorf("missing front matter"))
	}
	end := slices.IndexFunc(lines[1:], fence)
	if end < 0 {
		return fail(fmt.Errorf("unterminated front matter"))
	}
	end++
	block := strings.Join(lines[1:end], "\n") + "\n"
	var f domain.SkillFront
	if err := decodeFrontYAML([]byte(block), &f); err != nil {
		f = domain.SkillFront{}
		if decodeFrontYAML([]byte(fixUnquotedColons(block)), &f) != nil {
			return fail(err)
		}
	}
	return f, strings.TrimSpace(strings.Join(lines[end+1:], "\n")), nil
}

// decodeFrontYAML parses YAML into an AST first, rejecting aliases, deep
// nesting, and excessive nodes before decoding so alias-expansion bombs cannot
// allocate unbounded memory.
func decodeFrontYAML(raw []byte, out *domain.SkillFront) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	nodes := 0
	if err := checkYAMLNode(&doc, 0, &nodes); err != nil {
		return err
	}
	if doc.Kind == 0 {
		return nil
	}
	return doc.Decode(out)
}

func checkYAMLNode(n *yaml.Node, depth int, count *int) error {
	if n == nil {
		return nil
	}
	if depth > maxYAMLDepth {
		return fmt.Errorf("front matter YAML nesting exceeds %d", maxYAMLDepth)
	}
	*count++
	if *count > maxYAMLNodes {
		return fmt.Errorf("front matter YAML exceeds %d nodes", maxYAMLNodes)
	}
	if n.Kind == yaml.AliasNode {
		return fmt.Errorf("YAML aliases are not allowed in skill front matter")
	}
	for _, child := range n.Content {
		if err := checkYAMLNode(child, depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

// fixUnquotedColons quotes the top-level plain scalars whose value holds a
// ": ", which YAML reads as a nested mapping: some existing skills were
// written that way. Mappings, sequences and block scalars are left alone.
func fixUnquotedColons(block string) string {
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if !ok || value == "" || strings.ContainsRune("\"'|>{[", rune(value[0])) || !strings.Contains(value, ": ") {
			continue
		}
		for j := 1; j < len(value); j++ {
			if value[j] == '#' && (value[j-1] == ' ' || value[j-1] == '\t') {
				value = strings.TrimSpace(value[:j])
				break
			}
		}
		lines[i] = key + ": " + strconv.Quote(value)
	}
	return strings.Join(lines, "\n")
}
