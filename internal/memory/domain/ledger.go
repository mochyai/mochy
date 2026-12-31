package domain

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
)

// SeqInterval is a closed physical sequence range [Start, End] covered by one
// successful ReadSession page call.
type SeqInterval struct {
	Start kernel.Seq
	End   kernel.Seq
}

// LedgerOpKind classifies one committed filesystem tool call on a maintenance
// run's hidden branch.
type LedgerOpKind uint8

const (
	LedgerOpRead LedgerOpKind = iota
	LedgerOpMutate
)

// LedgerFSOp records the settled outcome of one filesystem tool call in order.
type LedgerFSOp struct {
	Kind          LedgerOpKind
	InRoot        bool
	IsStrictChild bool
	RelPath       string // normalized relative path inside memory root when InRoot
	Failed        bool
	ErrMsg        string // extracted error text when Failed
	IsFileRead    bool   // true for Read tool calls
}

// MaintenanceLedger summarizes the committed tool-call history of one hidden
// maintenance (librarian or gardener) branch.
type MaintenanceLedger struct {
	HasDanglingCall bool
	HasHardAbort    bool
	ReadRanges      map[kernel.BranchID][]SeqInterval
	FSOps           []LedgerFSOp
}

// MaintenanceExpectation states what a maintenance run must have completed for
// settlement to treat it as succeeded.
type MaintenanceExpectation struct {
	IsGarden               bool
	TargetBranch           kernel.BranchID
	TargetFromSeq          kernel.Seq
	TargetToSeq            kernel.Seq
	RequiredTruncatedReads []string
	FoldCase               bool
}

// VerifyMaintenanceLedger checks whether ledger satisfies exp:
//   - No dangling unsettled tool calls and no interrupted/cancelled tool calls.
//   - For librarian passes with a target range [TargetFromSeq, TargetToSeq]:
//     ReadSession calls must contiguously cover every sequence in the range.
//   - For librarian passes with truncated manual summary diffs: each truncated
//     summary path must have been Read successfully.
//   - For both librarian and gardener passes: no unrecovered write/edit/delete
//     failures and no unrecovered read hard errors (permission denied, I/O
//     errors, missing root directory, or out-of-root paths like "~/...").
//     Missing child directories or cards inside the memory root are benign
//     lookup misses and always allowed.
func VerifyMaintenanceLedger(exp MaintenanceExpectation, ledger MaintenanceLedger) (bool, string) {
	if ledger.HasDanglingCall {
		return false, "dangling unsettled tool call"
	}
	if ledger.HasHardAbort {
		return false, "interrupted or cancelled tool call"
	}
	if !exp.IsGarden && exp.TargetBranch != "" && exp.TargetToSeq >= exp.TargetFromSeq && exp.TargetToSeq > 0 {
		if !coversRange(ledger.ReadRanges[exp.TargetBranch], exp.TargetFromSeq, exp.TargetToSeq) {
			return false, "incomplete ReadSession range coverage"
		}
	}
	if !exp.IsGarden && len(exp.RequiredTruncatedReads) > 0 {
		readSet := make(map[string]bool, len(ledger.FSOps))
		for _, op := range ledger.FSOps {
			if op.IsFileRead && !op.Failed && op.InRoot && op.IsStrictChild {
				readSet[normLedgerPath(op.RelPath, exp.FoldCase)] = true
			}
		}
		for _, want := range exp.RequiredTruncatedReads {
			if !readSet[normLedgerPath(want, exp.FoldCase)] {
				return false, "truncated manual summary diff was not Read"
			}
		}
	}

	var unrecoveredMutateErr, unrecoveredOutOfRootRead bool
	hardReadErrs := map[string]bool{}
	for _, op := range ledger.FSOps {
		switch op.Kind {
		case LedgerOpMutate:
			if op.Failed {
				unrecoveredMutateErr = true
			} else {
				unrecoveredMutateErr = false
				unrecoveredOutOfRootRead = false
				delete(hardReadErrs, "")
			}
		case LedgerOpRead:
			key := normLedgerPath(op.RelPath, exp.FoldCase)
			if !op.Failed {
				if op.InRoot {
					unrecoveredOutOfRootRead = false
					delete(hardReadErrs, key)
				}
				continue
			}
			switch classifyReadError(op) {
			case readErrOutOfRoot:
				unrecoveredOutOfRootRead = true
			case readErrHard:
				hardReadErrs[key] = true
			}
		}
	}
	if unrecoveredMutateErr {
		return false, "unrecovered file mutation error"
	}
	if unrecoveredOutOfRootRead || len(hardReadErrs) > 0 {
		return false, "unrecovered file read error"
	}
	return true, ""
}

type readErrClass uint8

const (
	readErrBenign readErrClass = iota
	readErrOutOfRoot
	readErrHard
)

// classifyReadError classifies one failed read-only FS tool call in a single
// pass, matching tool error prefixes before inspecting generic phrases so card
// filenames like "permissions.md" or "outside.md" are never misclassified as
// permission or boundary hard errors.
func classifyReadError(op LedgerFSOp) readErrClass {
	if !op.InRoot {
		return readErrOutOfRoot
	}
	lower := strings.ToLower(strings.TrimSpace(op.ErrMsg))
	// Exact not-found formats produced by Read, Glob, Tree, and FileInfo.
	if isNotFoundErrorPrefix(lower) {
		if op.IsStrictChild {
			return readErrBenign
		}
		// The memory root directory itself is missing.
		return readErrHard
	}
	for _, hard := range []string{
		"permission denied",
		"access is denied",
		"operation not permitted",
		"path access denied",
		"outside allowed",
		"i/o error",
		"input/output error",
		"unreadable",
	} {
		if strings.Contains(lower, hard) {
			return readErrHard
		}
	}
	return readErrBenign
}

func isNotFoundErrorPrefix(lower string) bool {
	if strings.HasPrefix(lower, "file does not exist") ||
		strings.HasPrefix(lower, "directory does not exist") ||
		strings.HasPrefix(lower, "path does not exist") {
		return true
	}
	return strings.HasSuffix(lower, ": no such file or directory") ||
		strings.HasSuffix(lower, ": file does not exist") ||
		strings.HasSuffix(lower, ": not found")
}

func normLedgerPath(p string, foldCase bool) string {
	p = strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "/")
	if foldCase {
		return strings.ToLower(p)
	}
	return p
}

func coversRange(intervals []SeqInterval, from, to kernel.Seq) bool {
	if len(intervals) == 0 {
		return false
	}
	valid := make([]SeqInterval, 0, len(intervals))
	for _, iv := range intervals {
		if iv.Start > 0 && iv.End >= iv.Start {
			valid = append(valid, iv)
		}
	}
	if len(valid) == 0 {
		return false
	}
	slices.SortFunc(valid, func(a, b SeqInterval) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(b.End, a.End))
	})
	cur := valid[0]
	for _, next := range valid[1:] {
		if next.Start <= cur.End+1 {
			if next.End > cur.End {
				cur.End = next.End
			}
			continue
		}
		if cur.Start <= from && cur.End >= to {
			return true
		}
		cur = next
	}
	return cur.Start <= from && cur.End >= to
}
