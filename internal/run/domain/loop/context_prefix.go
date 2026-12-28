package loop

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/mochyai/mochy/internal/msg/wire"
)

// PrefixState captures the Layer-1 orthogonal hashes (per-tool canonical
// content digests, snapshot hash, instructions hash, epoch-frozen model
// instructions hash, and independent rolling message prefix hashes) so the
// next round can mechanically verify every invariant even across allowed tool
// additions or instruction switches.
type PrefixState struct {
	EpochID               wire.NodeRef
	ToolHashes            [][32]byte
	InstructionsHash      string
	ModelInstructionsHash string
	SnapshotHash          [32]byte
	BaseSnapshotHash      [32]byte
	MemoryHidden          bool
	PrefixHashes          [][32]byte
}

// PrefixState returns the Layer-1 prefix guard state for p.
func (p CompiledPlan) PrefixState() PrefixState {
	return p.prefixStateWith(HashSnapshot(p.Snapshot), p.PrefixHashes)
}

// ProjectedPrefixState returns the Layer-1 prefix guard state computed AFTER
// Stage-1 image projection/eviction so watermark evictions and degraded
// attachments are accurately captured by CheckPrefixDrift.
func (p CompiledPlan) ProjectedPrefixState(entries []wire.PathEntry, projected []ProjectedEntry) PrefixState {
	snapHash, rolling := CanonicalProjectedPrefixHash(p, entries, projected)
	return p.prefixStateWith(snapHash, rolling)
}

func (p CompiledPlan) prefixStateWith(snapHash [32]byte, prefixHashes [][32]byte) PrefixState {
	toolHashes := make([][32]byte, len(p.Tools))
	for i, t := range p.Tools {
		toolHashes[i] = hashCanonicalTool(t)
	}
	baseSnapHash := p.BaseSnapshotHash
	if baseSnapHash == ([32]byte{}) {
		baseSnapHash = snapHash
	}
	return PrefixState{
		EpochID:               p.EpochID,
		ToolHashes:            toolHashes,
		InstructionsHash:      p.InstructionsHash,
		ModelInstructionsHash: wire.InstructionsHash(p.ModelInstructions),
		SnapshotHash:          snapHash,
		BaseSnapshotHash:      baseSnapHash,
		MemoryHidden:          p.MemoryHidden,
		PrefixHashes:          slices.Clone(prefixHashes),
	}
}

// PrefixDriftReason classifies the prefix comparison between two rounds.
type PrefixDriftReason string

const (
	PrefixStable              PrefixDriftReason = ""
	PrefixAllowedNewEpoch     PrefixDriftReason = "new_epoch"
	PrefixAllowedToolsAdded   PrefixDriftReason = "tools_added"
	PrefixAllowedInstructions PrefixDriftReason = "instructions_changed"
	PrefixAllowedMemoryHidden PrefixDriftReason = "memory_hidden"
	PrefixUnexpectedDrift     PrefixDriftReason = "unexpected_drift"
)

// PrefixCheck is the outcome of CheckPrefixDrift.
type PrefixCheck struct {
	Drifted  bool
	Allowed  bool
	Reason   PrefixDriftReason
	PrevLen  int
	CurrLen  int
	PrevHash [32]byte
	CurrHash [32]byte
}

// HashTools returns the order-sensitive sha256 digest of tools.
func HashTools(tools []wire.ToolSnapshot) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("v1|tools:"))       // hash.Hash.Write never fails
	_, _ = h.Write(canonicalToolsJSON(tools)) // hash.Hash.Write never fails
	return [32]byte(h.Sum(nil))
}

// HashSnapshot returns the sha256 digest of the snapshot message as the
// model sees it before image projection: its parts and an older node's
// Extras. A text-only older node without Extras hashes as the native
// epoch of the same text does.
func HashSnapshot(s *Snapshot) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("v1|snapshot:"))                       // hash.Hash.Write never fails
	_, _ = h.Write(mustMarshalCanonical(canonicalSnapshotOf(s))) // hash.Hash.Write never fails
	return [32]byte(h.Sum(nil))
}

var msgPrefixSeed = sha256.Sum256([]byte("v1|msgs"))

// CanonicalPrefixHash computes the protocol-independent Layer-1 header hash
// over Tools + Instructions + Snapshot and the independent
// rolling message hashes H(0..N-1) over Handoff (when Segment != nil) followed
// by the normalized Body entries, hashing only model-visible stable fields.
func CanonicalPrefixHash(plan CompiledPlan, entries []wire.PathEntry) (header [32]byte, rolling [][32]byte) {
	toolsHash := plan.ToolsHash
	if toolsHash == ([32]byte{}) {
		toolsHash = HashTools(plan.Tools)
	}
	h := sha256.New()
	_, _ = h.Write([]byte("v1|tools_hash:"))                                                      // hash.Hash.Write never fails
	_, _ = h.Write(toolsHash[:])                                                                  // hash.Hash.Write never fails
	_, _ = h.Write([]byte("|sys:"))                                                               // hash.Hash.Write never fails
	_, _ = h.Write(canonicalSystemJSON(plan.Instructions, plan.ModelInstructions, plan.Snapshot)) // hash.Hash.Write never fails
	header = [32]byte(h.Sum(nil))

	msgCount := len(plan.Body)
	if plan.Segment != nil {
		msgCount++
	}
	if msgCount == 0 {
		return header, nil
	}
	rolling = make([][32]byte, 0, msgCount)
	prev := msgPrefixSeed
	step := func(msg canonicalMessage) {
		sh := sha256.New()
		_, _ = sh.Write(prev[:])                   // hash.Hash.Write never fails
		_, _ = sh.Write(mustMarshalCanonical(msg)) // hash.Hash.Write never fails
		prev = [32]byte(sh.Sum(nil))
		rolling = append(rolling, prev)
	}
	if plan.Segment != nil {
		step(canonicalMessage{Role: string(wire.RoleUser), Handoff: Handoff(plan.Segment.Summary)})
	}
	for _, s := range plan.Body {
		step(canonicalShownMessage(entries, s))
	}
	return header, rolling
}

// CanonicalProjectedPrefixHash computes the post-Stage-1 snapshot hash and
// rolling message prefix hashes over projected entries (matching
// plan.ProjectionBody() order: Snapshot.Own first when present, then Body).
// Entries rewritten by image eviction/degradation hash their projected parts
// rather than raw timeline entries so CheckPrefixDrift catches eviction drift.
func CanonicalProjectedPrefixHash(plan CompiledPlan, entries []wire.PathEntry, projected []ProjectedEntry) (snapHash [32]byte, rolling [][32]byte) {
	body := projected
	snap := plan.Snapshot
	if snap != nil && snap.Own && len(body) > 0 {
		own := body[0]
		body = body[1:]
		if own.Modified {
			cp := *snap
			cp.Node = own.Node
			snap = &cp
		}
	}
	snapHash = HashSnapshot(snap)

	msgCount := len(body)
	if plan.Segment != nil {
		msgCount++
	}
	if msgCount == 0 {
		return snapHash, nil
	}
	rolling = make([][32]byte, 0, msgCount)
	prev := msgPrefixSeed
	step := func(msg canonicalMessage) {
		sh := sha256.New()
		_, _ = sh.Write(prev[:])                   // hash.Hash.Write never fails
		_, _ = sh.Write(mustMarshalCanonical(msg)) // hash.Hash.Write never fails
		prev = [32]byte(sh.Sum(nil))
		rolling = append(rolling, prev)
	}
	if plan.Segment != nil {
		step(canonicalMessage{Role: string(wire.RoleUser), Handoff: Handoff(plan.Segment.Summary)})
	}
	for _, pe := range body {
		if pe.Modified {
			step(canonicalNodeMessage(pe.Node))
		} else {
			step(canonicalShownMessage(entries, pe.Shown))
		}
	}
	return snapHash, rolling
}

func canonicalNodeMessage(n wire.Node) canonicalMessage {
	role := string(n.Role)
	if n.Role == wire.RoleInjection {
		role = string(wire.RoleUser)
	}
	return canonicalMessage{
		Role:   role,
		Parts:  canonicalParts(n.Parts),
		Extras: canonicalExtrasOf(n.Extras),
	}
}

// CheckPrefixDrift compares two consecutive rounds' Layer-1 PrefixStates.
// Prefix changes are allowed only on explicit boundary events: new Epoch,
// scheme-A tail tool addition, or user-initiated instruction change.
// Inside an Epoch, message prefix invariance, snapshot invariance, and
// tool prefix invariance (tools[0..prevLen-1]) are always enforced even when
// tools are appended or instructions change.
func CheckPrefixDrift(prev, curr PrefixState) PrefixCheck {
	base := PrefixCheck{
		PrevLen: len(prev.PrefixHashes),
		CurrLen: len(curr.PrefixHashes),
	}
	if len(prev.PrefixHashes) > 0 {
		base.PrevHash = prev.PrefixHashes[len(prev.PrefixHashes)-1]
		if len(curr.PrefixHashes) >= len(prev.PrefixHashes) {
			base.CurrHash = curr.PrefixHashes[len(prev.PrefixHashes)-1]
		}
	}

	if prev.EpochID != curr.EpochID {
		msgDrifted := len(curr.PrefixHashes) < len(prev.PrefixHashes) ||
			!slices.Equal(curr.PrefixHashes[:len(prev.PrefixHashes)], prev.PrefixHashes)
		base.Drifted = msgDrifted || !slices.Equal(prev.ToolHashes, curr.ToolHashes) ||
			prev.SnapshotHash != curr.SnapshotHash || prev.InstructionsHash != curr.InstructionsHash ||
			prev.ModelInstructionsHash != curr.ModelInstructionsHash
		base.Allowed = true
		base.Reason = PrefixAllowedNewEpoch
		return base
	}
	if len(curr.PrefixHashes) < len(prev.PrefixHashes) {
		base.Drifted = true
		base.Allowed = false
		base.Reason = PrefixUnexpectedDrift
		return base
	}
	for i, ph := range prev.PrefixHashes {
		if curr.PrefixHashes[i] != ph {
			base.Drifted = true
			base.Allowed = false
			base.Reason = PrefixUnexpectedDrift
			base.PrevHash = ph
			base.CurrHash = curr.PrefixHashes[i]
			return base
		}
	}
	if curr.BaseSnapshotHash != prev.BaseSnapshotHash {
		base.Drifted = true
		base.Allowed = false
		base.Reason = PrefixUnexpectedDrift
		base.PrevHash = prev.BaseSnapshotHash
		base.CurrHash = curr.BaseSnapshotHash
		return base
	}
	if curr.SnapshotHash != prev.SnapshotHash && curr.MemoryHidden == prev.MemoryHidden {
		base.Drifted = true
		base.Allowed = false
		base.Reason = PrefixUnexpectedDrift
		base.PrevHash = prev.SnapshotHash
		base.CurrHash = curr.SnapshotHash
		return base
	}
	if curr.ModelInstructionsHash != prev.ModelInstructionsHash {
		base.Drifted = true
		base.Allowed = false
		base.Reason = PrefixUnexpectedDrift
		base.PrevHash = sha256.Sum256([]byte(prev.ModelInstructionsHash))
		base.CurrHash = sha256.Sum256([]byte(curr.ModelInstructionsHash))
		return base
	}
	if len(curr.ToolHashes) < len(prev.ToolHashes) ||
		!slices.Equal(curr.ToolHashes[:len(prev.ToolHashes)], prev.ToolHashes) {
		base.Drifted = true
		base.Allowed = false
		base.Reason = PrefixUnexpectedDrift
		base.PrevHash = hashDigests(prev.ToolHashes)
		base.CurrHash = hashDigests(curr.ToolHashes)
		return base
	}
	if len(curr.ToolHashes) > len(prev.ToolHashes) {
		base.Drifted = true
		base.Allowed = true
		base.Reason = PrefixAllowedToolsAdded
		base.PrevHash = hashDigests(prev.ToolHashes)
		base.CurrHash = hashDigests(curr.ToolHashes)
		return base
	}
	if curr.InstructionsHash != prev.InstructionsHash {
		base.Drifted = true
		base.Allowed = true
		base.Reason = PrefixAllowedInstructions
		base.PrevHash = sha256.Sum256([]byte(prev.InstructionsHash))
		base.CurrHash = sha256.Sum256([]byte(curr.InstructionsHash))
		return base
	}
	if curr.SnapshotHash != prev.SnapshotHash {
		base.Drifted = true
		base.Allowed = true
		base.Reason = PrefixAllowedMemoryHidden
		base.PrevHash = prev.SnapshotHash
		base.CurrHash = curr.SnapshotHash
		return base
	}
	base.Drifted = false
	base.Allowed = true
	base.Reason = PrefixStable
	return base
}

func hashCanonicalTool(t wire.ToolSnapshot) [32]byte {
	return sha256.Sum256(mustMarshalCanonical(canonicalTool{
		Hash:          t.Hash,
		Name:          t.Name,
		Desc:          t.Desc,
		ParamsJSON:    canonicalRawJSON(t.ParamsJSON),
		CompatVersion: normCompatVersion(t.CompatVersion),
	}))
}

func hashDigests(ds [][32]byte) [32]byte {
	h := sha256.New()
	for _, d := range ds {
		_, _ = h.Write(d[:]) // hash.Hash.Write never fails
	}
	return [32]byte(h.Sum(nil))
}

type canonicalTool struct {
	Hash          string          `json:"hash"`
	Name          string          `json:"name"`
	Desc          string          `json:"desc"`
	ParamsJSON    json.RawMessage `json:"params_json,omitempty"`
	CompatVersion int             `json:"compat_version"`
}

func canonicalToolsJSON(tools []wire.ToolSnapshot) []byte {
	out := make([]canonicalTool, len(tools))
	for i, t := range tools {
		out[i] = canonicalTool{
			Hash:          t.Hash,
			Name:          t.Name,
			Desc:          t.Desc,
			ParamsJSON:    canonicalRawJSON(t.ParamsJSON),
			CompatVersion: normCompatVersion(t.CompatVersion),
		}
	}
	return mustMarshalCanonical(out)
}

type canonicalSystem struct {
	Instructions      string            `json:"instructions"`
	ModelInstructions string            `json:"model_instructions,omitempty"`
	Snapshot          *canonicalMessage `json:"snapshot,omitempty"`
}

func canonicalSystemJSON(instructions, modelInstructions string, s *Snapshot) []byte {
	return mustMarshalCanonical(canonicalSystem{
		Instructions:      instructions,
		ModelInstructions: modelInstructions,
		Snapshot:          canonicalSnapshotOf(s),
	})
}

// canonicalSnapshotOf is the snapshot as a user message, nil for none.
func canonicalSnapshotOf(s *Snapshot) *canonicalMessage {
	if s == nil {
		return nil
	}
	return &canonicalMessage{
		Role:   string(wire.RoleUser),
		Parts:  canonicalParts(s.Parts()),
		Extras: canonicalExtrasOf(s.Node.Extras),
	}
}

type canonicalMessage struct {
	Role    string           `json:"role"`
	Handoff string           `json:"handoff,omitempty"`
	Parts   []canonicalPart  `json:"parts,omitempty"`
	Extras  *canonicalExtras `json:"extras,omitempty"`
}

type canonicalPart struct {
	T         string `json:"t"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"sig,omitempty"`
	Key       string `json:"key,omitempty"`
	Name      string `json:"name,omitempty"`
	Mime      string `json:"mime,omitempty"`
	Data      string `json:"data,omitempty"`
	CallID    string `json:"call,omitempty"`
	Args      string `json:"args,omitempty"`
	Index     *int   `json:"idx,omitempty"`
	Status    string `json:"status,omitempty"`
}

type canonicalExtraKV struct {
	Key   string          `json:"k"`
	Value json.RawMessage `json:"v"`
}

type canonicalExtras struct {
	Origin string             `json:"origin,omitempty"`
	Values []canonicalExtraKV `json:"values,omitempty"`
}

func canonicalShownMessage(entries []wire.PathEntry, s Shown) canonicalMessage {
	n, ok := entries[s.Index].Entry.(wire.Node)
	if !ok {
		// A context entry shows as the user message of its text, as an
		// injection node holding that one text part does.
		return canonicalMessage{Role: string(wire.RoleUser), Parts: canonicalParts(textParts(wire.ContextText(entries[s.Index].Entry)))}
	}
	switch s.Kind {
	case ShowText:
		var body wire.Parts
		for _, p := range n.Parts {
			switch p.(type) {
			case wire.Text, wire.Reasoning, wire.Image:
				body = append(body, p)
			}
		}
		_, text, _ := wire.SimpleAssistantBody(body)
		return canonicalMessage{
			Role:  string(wire.RoleAssistant),
			Parts: []canonicalPart{{T: "text", Text: text}},
		}
	case ShowAborted:
		var tc wire.ToolCall
		ordinal := 0
		for _, p := range n.Parts {
			if c, ok := p.(wire.ToolCall); ok {
				if ordinal == s.Call {
					tc = c
					break
				}
				ordinal++
			}
		}
		return canonicalMessage{
			Role: string(wire.RoleTool),
			Parts: []canonicalPart{{
				T:      "tool_result",
				CallID: tc.CallID,
				Name:   tc.Name,
				Status: string(wire.ToolError),
				Text:   TextAborted,
			}},
		}
	default:
		role := string(n.Role)
		if n.Role == wire.RoleInjection {
			role = string(wire.RoleUser)
		}
		return canonicalMessage{
			Role:   role,
			Parts:  canonicalParts(n.Parts),
			Extras: canonicalExtrasOf(n.Extras),
		}
	}
}

func canonicalParts(parts wire.Parts) []canonicalPart {
	if len(parts) == 0 {
		return nil
	}
	out := make([]canonicalPart, 0, len(parts))
	for _, p := range parts {
		switch v := p.(type) {
		case wire.Text:
			out = append(out, canonicalPart{T: "text", Text: v.Text})
		case wire.Reasoning:
			out = append(out, canonicalPart{T: "reasoning", Text: v.Text, Signature: v.Signature})
		case wire.Image:
			out = append(out, canonicalPart{T: "image", Key: v.Key, Mime: v.Mime, Data: v.Data})
		case wire.File:
			out = append(out, canonicalPart{T: "file", Key: v.Key, Name: v.Name, Mime: v.Mime})
		case wire.ToolCall:
			out = append(out, canonicalPart{T: "tool_call", CallID: v.CallID, Name: v.Name, Args: v.Args, Index: v.Index})
		case wire.ToolResult:
			out = append(out, canonicalPart{T: "tool_result", CallID: v.CallID, Name: v.Name, Status: string(v.Status), Text: v.Content})
		}
	}
	return out
}

// canonicalExtrasOf covers runtime-only values with the others: both are
// replayed, and the registry keeps their keys distinct.
func canonicalExtrasOf(x wire.Extras) *canonicalExtras {
	values := x.Values
	if len(x.Runtime) > 0 {
		values = maps.Clone(x.Values)
		if values == nil {
			values = map[string]json.RawMessage{}
		}
		maps.Copy(values, x.Runtime)
	}
	if x.Origin == "" && len(values) == 0 {
		return nil
	}
	ce := &canonicalExtras{Origin: x.Origin}
	if len(values) > 0 {
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		ce.Values = make([]canonicalExtraKV, len(keys))
		for i, k := range keys {
			ce.Values[i] = canonicalExtraKV{Key: k, Value: canonicalRawJSON(values[k])}
		}
	}
	return ce
}

func canonicalRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return trimmed
	}
	return mustMarshalCanonical(v)
}

func mustMarshalCanonical(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(fmt.Sprintf("loop: canonical json encode %T: %v", v, err))
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}
