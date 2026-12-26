package wire

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
)

func nulNode() Node {
	const nul = "a\x00b"
	instr := nul
	modelInstr := nul
	return Node{ID: "n", Role: RoleTool, ClientID: nul, FinishReason: nul,
		Parts: Parts{ToolResult{CallID: "c1", Name: nul, Content: nul, File: &tool.FileState{Path: nul}},
			Text{Text: nul}, Reasoning{Text: nul, Signature: nul}, File{Key: "k", Name: nul},
			ToolCall{CallID: "c2", Name: nul, Args: nul}},
		Extras:  Extras{Origin: nul, Values: map[string]json.RawMessage{"k": json.RawMessage(`"a\u0000b"`)}},
		Notices: []tool.FileNotice{{Path: nul, Text: nul}},
		Display: json.RawMessage(`{"x":"a\u0000b"}`),
		ContextEpoch: &ContextEpoch{
			SegmentID:         nul,
			Tools:             []ToolRef{{Name: nul, Hash: nul}},
			DisabledTools:     []string{nul},
			Instructions:      nul,
			InstructionsHash:  nul,
			ModelInstructions: nul,
			MemoryFragments:   []string{nul},
			Env: EnvState{
				Skills:         []SkillSummary{{Name: nul, Description: nul}},
				SavedAgents:    []PresetSummary{{ID: nul, Name: nul, Description: nul}},
				CloudSpace:     CloudSpaceState{Available: true, SpaceID: nul, LastSpaceID: nul, HostScope: nul},
				WebMonth:       nul,
				MemoryEnabled:  true,
				MemorySections: []string{nul},
			},
			Reason: nul,
			RecoveredSkills: []RecoveredSkill{
				{Name: nul, ContentHash: nul, Truncated: true},
			},
		},
		ContextDelta: &ContextDelta{
			AddTools:             []ToolRef{{Name: nul, Hash: nul}},
			DisableTools:         []string{nul},
			EnableTools:          []string{nul},
			SetInstructions:      &instr,
			InstructionsHash:     nul,
			SetModelInstructions: &modelInstr,
			SkillsAdded:          []SkillSummary{{Name: nul, Description: nul}},
			SkillsUpdated:        []SkillSummary{{Name: nul, Description: nul}},
			SkillsRemoved:        []string{nul},
			AgentsAdded:          []PresetSummary{{ID: nul, Name: nul, Description: nul}},
			AgentsUpdated:        []PresetSummary{{ID: nul, Name: nul, Description: nul}},
			AgentsRemoved:        []string{nul},
			CloudSpace:           &CloudSpaceState{Available: true, SpaceID: nul, LastSpaceID: nul, HostScope: nul},
		},
	}
}

// A stored node holds no NUL, raw or escaped, in any text it stores.
func TestSanitizedStoresNoNUL(t *testing.T) {
	b, err := json.Marshal(Sanitized(nulNode()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `\u0000`) || strings.IndexByte(string(b), 0) >= 0 {
		t.Fatalf("sanitized node holds NUL: %s", b)
	}
}

// The caller keeps its node: a writer that still shows the raw text sees
// it unchanged after storing the sanitized copy.
func TestSanitizedLeavesItsInputAlone(t *testing.T) {
	n := nulNode()
	Sanitized(n)
	if !reflect.DeepEqual(n, nulNode()) {
		t.Fatalf("Sanitized changed its input: %#v", n)
	}
}

// A node with nothing to replace is stored as it is.
func TestSanitizedKeepsCleanNode(t *testing.T) {
	n := Node{ID: "u", Role: RoleUser, Parts: Parts{Text{Text: "hi"}, Image{Key: "k", Mime: "image/png"}}}
	if got := Sanitized(n); !reflect.DeepEqual(got, n) {
		t.Fatalf("Sanitized = %#v, want %#v", got, n)
	}
}

// SanitizedEnv carries every field of EnvState and its nested structs:
// one it dropped would read as a change at every boundary and open a new
// epoch each time.
func TestSanitizedEnvKeepsEveryField(t *testing.T) {
	e := EnvState{
		Skills:      []SkillSummary{{Name: "s", Description: "d"}},
		SavedAgents: []PresetSummary{{ID: "a", Name: "n", Description: "d"}},
		ImageModels: []ImageModelSummary{{ID: "im", Name: "Img", Description: "d"}},
		CloudSpace:  CloudSpaceState{Available: true, SpaceID: "sp", LastSpaceID: "sp", HostScope: "h", ReadCloudOff: true},
		ExecEnv: &ExecEnvState{
			FocusKind:  "persistent_workspace",
			FocusID:    "w_1",
			FocusName:  "工作区",
			Predicted:  true,
			OS:         "linux",
			Arch:       "amd64",
			Shell:      "/bin/sh",
			WorkDir:    "/work",
			Image:      "debian:12",
			CreateKind: "persistent_workspace",
			EnvLocked:  true,
			NoSandbox:  true,
			Mounted:    []MountedEnv{{Kind: "user_machine", ID: "m1", Name: "Mac"}},
		},
		WebMonth:           "May 2026",
		MemoryEnabled:      true,
		MemorySections:     []string{"home", "work"},
		MemoryReadOnly:     true,
		MemoryGuideVersion: 1,
	}
	assertNoZeroFields(t, "EnvState", reflect.ValueOf(e))
	if got := SanitizedEnv(e); !reflect.DeepEqual(got, e) {
		t.Fatalf("SanitizedEnv = %#v, want %#v", got, e)
	}
}

func assertNoZeroFields(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			t.Fatalf("%s is nil; set every field here", path)
		}
		assertNoZeroFields(t, path, v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			fv := v.Field(i)
			fp := path + "." + f.Name
			if fv.IsZero() {
				t.Fatalf("%s is zero; set every field here", fp)
			}
			assertNoZeroFields(t, fp, fv)
		}
	case reflect.Slice:
		if v.Len() == 0 {
			t.Fatalf("%s is empty; set at least one element here", path)
		}
		for i := range v.Len() {
			assertNoZeroFields(t, path+"[]", v.Index(i))
		}
	}
}

func TestSanitizedEntrySegmentAndFailure(t *testing.T) {
	const nul = "a\x00b"
	const clean = "a\uFFFDb"
	at := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

	segIn := Segment{UpTo: NodeRef{Branch: "b1", Seq: 3}, Summary: nul}
	segOut, ok := SanitizedEntry(segIn).(Segment)
	if !ok {
		t.Fatalf("SanitizedEntry(Segment) returned %T", SanitizedEntry(segIn))
	}
	if segOut.Summary != clean || segOut.UpTo != segIn.UpTo {
		t.Fatalf("sanitized Segment = %+v", segOut)
	}
	if segIn.Summary != nul {
		t.Fatalf("SanitizedEntry mutated input Segment: %+v", segIn)
	}

	stopIn := &RunStop{
		FailureKind: runevent.FailureUnavailable,
		Kind:        nul,
		Channel:     nul,
		ProviderID:  nul,
		Error:       nul,
		At:          at,
	}
	failIn := Failure{
		Run:          "r1",
		OnNode:       "n1",
		Kind:         runevent.FailureUnavailable,
		Message:      nul,
		FinishReason: nul,
		Stop:         stopIn,
	}
	failOut, ok := SanitizedEntry(failIn).(Failure)
	if !ok {
		t.Fatalf("SanitizedEntry(Failure) returned %T", SanitizedEntry(failIn))
	}
	b, err := json.Marshal(failOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `\u0000`) || strings.IndexByte(string(b), 0) >= 0 {
		t.Fatalf("sanitized Failure holds NUL: %s", b)
	}
	wantFail := Failure{
		Run:          "r1",
		OnNode:       "n1",
		Kind:         runevent.FailureUnavailable,
		Message:      clean,
		FinishReason: clean,
		Stop: &RunStop{
			FailureKind: runevent.FailureUnavailable,
			Kind:        clean,
			Channel:     clean,
			ProviderID:  clean,
			Error:       clean,
			At:          at,
		},
	}
	if !reflect.DeepEqual(failOut, wantFail) {
		t.Fatalf("sanitized Failure = %#v, want %#v", failOut, wantFail)
	}
	// Caller's RunStop pointer must not be mutated in place.
	if stopIn.Kind != nul || stopIn.Channel != nul || stopIn.ProviderID != nul || stopIn.Error != nul {
		t.Fatalf("SanitizedEntry mutated input RunStop: %+v", stopIn)
	}

	// Nil Stop stays nil and clean Failure is preserved.
	cleanFail := Failure{Run: "r2", Kind: runevent.FailureInternal, Message: "ok", FinishReason: "error"}
	if got := SanitizedEntry(cleanFail); !reflect.DeepEqual(got, cleanFail) {
		t.Fatalf("SanitizedEntry(clean Failure) = %#v, want %#v", got, cleanFail)
	}
}
