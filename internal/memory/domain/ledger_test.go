package domain

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestVerifyMaintenanceLedger(t *testing.T) {
	t.Parallel()
	const br kernel.BranchID = "b-src"

	cases := []struct {
		name   string
		exp    MaintenanceExpectation
		ledger MaintenanceLedger
		wantOK bool
	}{
		{
			name: "librarian contiguous multipage coverage without writes passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 120},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{
					br: {{Start: 2, End: 50}, {Start: 51, End: 90}, {Start: 91, End: 120}},
				},
			},
			wantOK: true,
		},
		{
			name: "librarian stopped halfway fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 120},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{
					br: {{Start: 2, End: 50}},
				},
			},
			wantOK: false,
		},
		{
			name: "librarian gap between pages fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 120},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{
					br: {{Start: 2, End: 50}, {Start: 60, End: 120}},
				},
			},
			wantOK: false,
		},
		{
			name: "librarian baseline-only empty coverage fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 10},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{},
			},
			wantOK: false,
		},
		{
			name: "truncated manual diff without Read fails",
			exp: MaintenanceExpectation{
				RequiredTruncatedReads: []string{GlobalSummaryRelPath},
			},
			ledger: MaintenanceLedger{},
			wantOK: false,
		},
		{
			name: "truncated manual diff with Read passes (case-folded)",
			exp: MaintenanceExpectation{
				RequiredTruncatedReads: []string{GlobalSummaryRelPath},
				FoldCase:               true,
			},
			ledger: MaintenanceLedger{
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "Global/Summary.md", IsFileRead: true},
				},
			},
			wantOK: true,
		},
		{
			name:   "untruncated manual diff without tool calls passes",
			exp:    MaintenanceExpectation{},
			ledger: MaintenanceLedger{},
			wantOK: true,
		},
		{
			name: "benign child not-found probe allowed even when filename contains permission or outside",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "sections/work/cards/permissions.md", Failed: true, ErrMsg: "File does not exist: space:/.agents/memories/sections/work/cards/permissions.md"},
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "sections/outside", Failed: true, ErrMsg: "Directory does not exist: sections/outside"},
				},
			},
			wantOK: true,
		},
		{
			name: "benign child not-found probe does not clear prior permission denied error",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: true, ErrMsg: "permission denied"},
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/b.md", Failed: true, ErrMsg: "File does not exist"},
				},
			},
			wantOK: false,
		},
		{
			name: "reading another file does not heal permission denied on a.md",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: true, ErrMsg: "permission denied"},
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/summary.md", Failed: false, IsFileRead: true},
				},
			},
			wantOK: false,
		},
		{
			name: "transient i/o error healed by retrying same file passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: true, ErrMsg: "read global/cards/a.md: input/output error"},
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: false, IsFileRead: true},
				},
			},
			wantOK: true,
		},
		{
			name: "ordinary non-hard read error (Path is a directory) without subsequent write passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "sections/work", Failed: true, ErrMsg: "Path is a directory"},
				},
			},
			wantOK: true,
		},
		{
			name: "bad glob syntax without subsequent write passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: false, RelPath: "", Failed: true, ErrMsg: "invalid glob pattern"},
				},
			},
			wantOK: true,
		},
		{
			name: "missing root directory itself fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: false, RelPath: "", Failed: true, ErrMsg: "Directory does not exist"},
				},
			},
			wantOK: false,
		},
		{
			name: "missing root directory healed by subsequent write passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: false, RelPath: "", Failed: true, ErrMsg: "Directory does not exist"},
					{Kind: LedgerOpMutate, Failed: false},
				},
			},
			wantOK: true,
		},
		{
			name: "permission denied on card not healed by subsequent write",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: true, ErrMsg: "permission denied"},
					{Kind: LedgerOpMutate, Failed: false},
				},
			},
			wantOK: false,
		},
		{
			name: "unrecovered out-of-root tilde path fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: false, Failed: true, ErrMsg: "outside allowed root"},
				},
			},
			wantOK: false,
		},
		{
			name: "out-of-root tilde path recovered by valid in-root read passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: false, Failed: true, ErrMsg: "outside allowed root"},
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/summary.md", Failed: false, IsFileRead: true},
				},
			},
			wantOK: true,
		},
		{
			name: "mutating failure healed by subsequent write passes",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpMutate, Failed: true, ErrMsg: "invalid card frontmatter"},
					{Kind: LedgerOpMutate, Failed: false},
				},
			},
			wantOK: true,
		},
		{
			name: "unrecovered mutating failure fails",
			exp:  MaintenanceExpectation{TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 5},
			ledger: MaintenanceLedger{
				ReadRanges: map[kernel.BranchID][]SeqInterval{br: {{Start: 2, End: 5}}},
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpMutate, Failed: true, ErrMsg: "permission denied"},
				},
			},
			wantOK: false,
		},
		{
			name: "gardener skips ReadSession and checks hard/write errors only",
			exp:  MaintenanceExpectation{IsGarden: true, TargetBranch: br, TargetFromSeq: 2, TargetToSeq: 50},
			ledger: MaintenanceLedger{
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpRead, InRoot: true, IsStrictChild: true, RelPath: "global/cards/a.md", Failed: false},
				},
			},
			wantOK: true,
		},
		{
			name: "gardener blocks unrecovered write failure",
			exp:  MaintenanceExpectation{IsGarden: true},
			ledger: MaintenanceLedger{
				FSOps: []LedgerFSOp{
					{Kind: LedgerOpMutate, Failed: true, ErrMsg: "disk full"},
				},
			},
			wantOK: false,
		},
		{
			name:   "dangling tool call fails",
			exp:    MaintenanceExpectation{IsGarden: true},
			ledger: MaintenanceLedger{HasDanglingCall: true},
			wantOK: false,
		},
		{
			name:   "interrupted or cancelled tool call fails",
			exp:    MaintenanceExpectation{IsGarden: true},
			ledger: MaintenanceLedger{HasHardAbort: true},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := VerifyMaintenanceLedger(tc.exp, tc.ledger)
			if ok != tc.wantOK {
				t.Fatalf("VerifyMaintenanceLedger() = (%v, %q), want %v", ok, reason, tc.wantOK)
			}
		})
	}
}
