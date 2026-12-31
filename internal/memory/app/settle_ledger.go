package app

import (
	"context"
	"encoding/json"
	"path"
	"path/filepath"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type pendingLedgerCall struct {
	name string
	args string
}

// readMaintenanceLedgerTx reads the hidden maintenance branch's committed
// physical entries inside tx (before LockScope) and builds a MaintenanceLedger,
// streaming each matched ToolResult into the summary immediately so full tool
// outputs are not buffered across pages.
func (s *Service) readMaintenanceLedgerTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (domain.MaintenanceLedger, error) {
	var out domain.MaintenanceLedger
	if branch == "" || s.d.Conv == nil {
		return out, nil
	}
	br := s.d.Conv.Bind(tx, nil).Branches()
	var root RootSpec
	if s.d.Tree != nil {
		root = s.d.Tree.Root()
	}
	out.ReadRanges = map[kernel.BranchID][]domain.SeqInterval{}

	pending := map[string][]pendingLedgerCall{}
	unmatchedCount := 0

	const pageSize = 64
	for cur := kernel.Seq(1); ; {
		sl, err := br.ReadPhysicalRange(ctx, owner, branch, cur, cur+pageSize-1)
		if isGone(err) {
			return out, nil
		}
		if err != nil {
			return domain.MaintenanceLedger{}, err
		}
		if len(sl.Entries) == 0 {
			break
		}
		for _, entry := range sl.Entries {
			node, ok := entry.Entry.(wire.Node)
			if !ok || node.Superseded {
				continue
			}
			switch node.Role {
			case wire.RoleAssistant:
				for _, p := range node.Parts {
					tc, ok := p.(wire.ToolCall)
					if !ok {
						continue
					}
					unmatchedCount++
					if tc.CallID != "" {
						pending[tc.CallID] = append(pending[tc.CallID], pendingLedgerCall{
							name: tc.Name,
							args: tc.Args,
						})
					}
				}
			case wire.RoleTool:
				for _, p := range node.Parts {
					tr, ok := p.(wire.ToolResult)
					if !ok {
						continue
					}
					q := pending[tr.CallID]
					if len(q) == 0 {
						continue
					}
					call := q[0]
					if len(q) == 1 {
						delete(pending, tr.CallID)
					} else {
						pending[tr.CallID] = q[1:]
					}
					unmatchedCount--
					recordSettledToolCall(&out, root, owner, call, tr)
				}
			}
		}
		if sl.ToSeq >= sl.Head || sl.ToSeq < cur {
			break
		}
		cur = sl.ToSeq + 1
	}
	if unmatchedCount > 0 {
		out.HasDanglingCall = true
	}
	return out, nil
}

func recordSettledToolCall(out *domain.MaintenanceLedger, root RootSpec, owner kernel.OwnerID, call pendingLedgerCall, tr wire.ToolResult) {
	failed, hardStatus, errMsg := classifyToolResultError(tr)
	if hardStatus {
		out.HasHardAbort = true
	}
	name := call.name
	if name == "" {
		name = tr.Name
	}
	switch name {
	case toolReadSessionName:
		if failed {
			return
		}
		if b, iv, ok := extractReadSessionRange(owner, call.args, tr.Content); ok {
			out.ReadRanges[b] = append(out.ReadRanges[b], iv)
		}
	case toolsdomain.ToolRead, toolsdomain.ToolGlob, toolsdomain.ToolGrep, toolsdomain.ToolTree, toolsdomain.ToolFileInfo:
		inRoot, isStrictChild, relPath := resolveReadToolTarget(root, name, call.args)
		out.FSOps = append(out.FSOps, domain.LedgerFSOp{
			Kind:          domain.LedgerOpRead,
			InRoot:        inRoot,
			IsStrictChild: isStrictChild,
			RelPath:       relPath,
			Failed:        failed,
			ErrMsg:        errMsg,
			IsFileRead:    name == toolsdomain.ToolRead,
		})
	case toolsdomain.ToolWrite, toolsdomain.ToolEdit, toolsdomain.ToolDelete, toolsdomain.ToolCopy, toolsdomain.ToolMove:
		out.FSOps = append(out.FSOps, domain.LedgerFSOp{
			Kind:   domain.LedgerOpMutate,
			Failed: failed,
			ErrMsg: errMsg,
		})
	}
}

func classifyToolResultError(tr wire.ToolResult) (failed bool, hardStatus bool, errMsg string) {
	if tr.Status == wire.ToolInterrupted || tr.Status == wire.ToolCancelled {
		return true, true, string(tr.Status)
	}
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(tr.Content), &payload); err == nil && payload.Error != "" {
		return true, false, payload.Error
	}
	if tr.Status != "" && tr.Status != wire.ToolOK {
		return true, false, tr.Content
	}
	return false, false, ""
}

func extractReadSessionRange(owner kernel.OwnerID, rawArgs, rawContent string) (kernel.BranchID, domain.SeqInterval, bool) {
	var args struct {
		SessionID string `json:"session_id"`
		Cursor    string `json:"cursor"`
		FromSeq   *int64 `json:"from_seq"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || args.SessionID == "" {
		return "", domain.SeqInterval{}, false
	}
	target := kernel.BranchID(args.SessionID)
	var pageStart kernel.Seq
	switch {
	case args.Cursor != "":
		_, start, _, ok := runapp.DecodeSeqRangeCursor(args.Cursor, owner, target)
		if !ok {
			return "", domain.SeqInterval{}, false
		}
		pageStart = start
	case args.FromSeq != nil && *args.FromSeq >= 1:
		pageStart = max(kernel.Seq(*args.FromSeq), 2)
	default:
		return "", domain.SeqInterval{}, false
	}
	var res struct {
		Page struct {
			ToSeq int64 `json:"toSeq"`
		} `json:"page"`
	}
	if err := json.Unmarshal([]byte(rawContent), &res); err != nil {
		return "", domain.SeqInterval{}, false
	}
	pageEnd := kernel.Seq(res.Page.ToSeq)
	if pageEnd < pageStart {
		return "", domain.SeqInterval{}, false
	}
	return target, domain.SeqInterval{Start: pageStart, End: pageEnd}, true
}

func resolveReadToolTarget(root RootSpec, toolName, rawArgs string) (inRoot bool, isStrictChild bool, relPath string) {
	var args struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return false, false, ""
	}

	var raw string
	switch toolName {
	case toolsdomain.ToolRead:
		raw = args.FilePath
	case toolsdomain.ToolTree, toolsdomain.ToolGrep, toolsdomain.ToolFileInfo:
		raw = args.Path
		if raw == "" && (toolName == toolsdomain.ToolTree || toolName == toolsdomain.ToolGrep) && root.Space == toolrt.PathSpaceWorld {
			return true, false, ""
		}
	case toolsdomain.ToolGlob:
		if dir, _, ok, err := toolsdomain.SpaceGlob(args.Pattern); ok && err == nil {
			raw = resourceuri.FormatSpace(dir)
		} else if base, _, ok := toolsdomain.AbsGlob(args.Pattern); ok {
			raw = base
		} else {
			raw = args.Path
			if raw == "" && root.Space == toolrt.PathSpaceWorld {
				return true, false, ""
			}
		}
	}
	return matchRootTarget(root, raw)
}

func matchRootTarget(root RootSpec, raw string) (inRoot bool, isStrictChild bool, relPath string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, false, ""
	}
	switch root.Space {
	case toolrt.PathSpaceCloud:
		ref, err := resourceuri.Parse(raw)
		if err != nil || ref.Kind != resourceuri.KindSpace {
			return false, false, ""
		}
		rel, ok := toolrt.RelUnderRoot(toolrt.PathSpaceCloud, ref.Path, root.Prefix, root.FoldCase)
		return ok, ok && rel != "", rel
	case toolrt.PathSpaceWorld:
		if strings.HasPrefix(raw, "~") {
			return false, false, ""
		}
		if ref, err := resourceuri.Parse(raw); err != nil || ref.Kind != resourceuri.KindPath {
			return false, false, ""
		}
		cand := strings.ReplaceAll(raw, "\\", "/")
		base := filepath.ToSlash(root.Prefix)
		if !strings.HasPrefix(cand, "/") && !isDrivePrefixed(cand) {
			cand = path.Join(base, cand)
		}
		rel, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, cand, base, root.FoldCase)
		return ok, ok && rel != "", rel
	default:
		return false, false, ""
	}
}

func isDrivePrefixed(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func (s *Service) verifyMaintenanceLedger(
	st domain.MemoryState,
	run kernel.RunID,
	isGarden bool,
	targetFromSeq, targetToSeq kernel.Seq,
	ledger domain.MaintenanceLedger,
) (bool, string) {
	var truncatedReads []string
	if !isGarden {
		for sumPath, h := range st.HandedEdits {
			if h.RunID == run && h.DiffTruncated {
				truncatedReads = append(truncatedReads, sumPath)
			}
		}
	}
	foldCase := false
	if s.d.Tree != nil {
		foldCase = s.d.Tree.Root().FoldCase
	}
	return domain.VerifyMaintenanceLedger(domain.MaintenanceExpectation{
		IsGarden:               isGarden,
		TargetBranch:           st.Active.Branch,
		TargetFromSeq:          targetFromSeq,
		TargetToSeq:            targetToSeq,
		RequiredTruncatedReads: truncatedReads,
		FoldCase:               foldCase,
	}, ledger)
}
