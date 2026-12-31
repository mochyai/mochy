package execenv

import (
	"regexp/syntax"
	"slices"
	"strings"
)

type walkBranchConstraint struct {
	dirPrefix   string // static slash-separated directory prefix ("" for root)
	singleLevel bool   // true when remainder after dirPrefix cannot match '/'
}

func (c walkBranchConstraint) allowsDir(relDir string) bool {
	if c.dirPrefix == "" {
		return !c.singleLevel
	}
	if relDir == c.dirPrefix || strings.HasPrefix(c.dirPrefix, relDir+"/") {
		return true
	}
	return !c.singleLevel && strings.HasPrefix(relDir, c.dirPrefix+"/")
}

// buildWalkDirPruner parses MatchRegex with Go's regexp/syntax (the exact RE2
// parser used by regexp.Compile) to conservatively prune directories that
// cannot contain any matching regular file. Returns nil (disabling pruning)
// whenever any branch is unanchored or otherwise unconstrained.
func buildWalkDirPruner(patterns []string) func(relDir string) bool {
	if len(patterns) == 0 {
		return nil
	}
	var constraints []walkBranchConstraint
	for _, pat := range patterns {
		re, err := syntax.Parse(pat, syntax.Perl)
		if err != nil {
			return nil
		}
		cs, ok := extractConstraints(re.Simplify())
		if !ok || len(constraints)+len(cs) > MaxWalkPatterns {
			return nil
		}
		constraints = append(constraints, cs...)
	}
	if len(constraints) == 0 {
		return nil
	}
	return func(relDir string) bool {
		for _, c := range constraints {
			if c.allowsDir(relDir) {
				return true
			}
		}
		return false
	}
}

func extractConstraints(re *syntax.Regexp) ([]walkBranchConstraint, bool) {
	switch re.Op {
	case syntax.OpCapture:
		if len(re.Sub) != 1 {
			return nil, false
		}
		return extractConstraints(re.Sub[0])
	case syntax.OpAlternate:
		var out []walkBranchConstraint
		for _, sub := range re.Sub {
			cs, ok := extractConstraints(sub)
			if !ok || len(out)+len(cs) > MaxWalkPatterns {
				return nil, false
			}
			out = append(out, cs...)
		}
		return out, len(out) > 0
	default:
		nodes := flattenConcat(re)
		if len(nodes) == 0 || nodes[0].Op != syntax.OpBeginText {
			return nil, false
		}
		return extractConcatConstraints("", nodes[1:])
	}
}

func flattenConcat(re *syntax.Regexp) []*syntax.Regexp {
	switch re.Op {
	case syntax.OpCapture:
		if len(re.Sub) == 1 {
			return flattenConcat(re.Sub[0])
		}
	case syntax.OpConcat:
		var out []*syntax.Regexp
		for _, sub := range re.Sub {
			out = append(out, flattenConcat(sub)...)
		}
		return out
	}
	return []*syntax.Regexp{re}
}

func extractConcatConstraints(prefix string, nodes []*syntax.Regexp) ([]walkBranchConstraint, bool) {
	var lit strings.Builder
	lit.WriteString(prefix)
	i := 0
	for i < len(nodes) && nodes[i].Op == syntax.OpLiteral && nodes[i].Flags&syntax.FoldCase == 0 {
		lit.WriteString(string(nodes[i].Rune))
		i++
	}
	curLit := lit.String()

	// Expand an alternation immediately following the literal prefix (e.g.
	// "^(?:src|cmd)/..."), keeping branch count bounded.
	if i < len(nodes) && nodes[i].Op == syntax.OpAlternate && len(nodes[i].Sub) <= MaxWalkPatterns {
		rest := nodes[i+1:]
		var out []walkBranchConstraint
		for _, alt := range nodes[i].Sub {
			altNodes := append(flattenConcat(alt), rest...)
			cs, ok := extractConcatConstraints(curLit, altNodes)
			if !ok || len(out)+len(cs) > MaxWalkPatterns {
				return nil, false
			}
			out = append(out, cs...)
		}
		return out, len(out) > 0
	}

	var dirPrefix string
	remLit := curLit
	if slash := strings.LastIndexByte(curLit, '/'); slash >= 0 {
		dirPrefix = curLit[:slash]
		for _, seg := range strings.Split(dirPrefix, "/") {
			if seg == "" || seg == "." || seg == ".." {
				return nil, false
			}
		}
		remLit = curLit[slash+1:]
	}

	// Single-level pruning is sound only when the expression is anchored at the
	// end of text (e.g. "$"); an unanchored suffix like "^foo" matches "foo/bar".
	anchoredEnd := len(nodes) > 0 && nodes[len(nodes)-1].Op == syntax.OpEndText
	canMatchSlash := !anchoredEnd || strings.ContainsRune(remLit, '/')
	if !canMatchSlash {
		for _, n := range nodes[i:] {
			if astCanMatchSlash(n) {
				canMatchSlash = true
				break
			}
		}
	}
	return []walkBranchConstraint{{
		dirPrefix:   dirPrefix,
		singleLevel: !canMatchSlash,
	}}, true
}

func astCanMatchSlash(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return false
	case syntax.OpLiteral:
		return slices.Contains(re.Rune, '/')
	case syntax.OpCharClass:
		for i := 0; i+1 < len(re.Rune); i += 2 {
			if re.Rune[i] <= '/' && '/' <= re.Rune[i+1] {
				return true
			}
		}
		return false
	case syntax.OpCapture, syntax.OpConcat, syntax.OpAlternate,
		syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		for _, sub := range re.Sub {
			if astCanMatchSlash(sub) {
				return true
			}
		}
		return false
	default:
		// OpAnyChar, OpAnyCharNotNL, or any unrecognized op.
		return true
	}
}
