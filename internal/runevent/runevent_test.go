package runevent

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

var update = flag.Bool("update", false, "rewrite golden files")

func mustCustom(t *testing.T, name string, v any) Event {
	t.Helper()
	e, err := NewCustom(name, v)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func mustActivity(t *testing.T, message, kind string, v any) Event {
	t.Helper()
	e, err := NewActivitySnapshot(message, kind, v)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestEncodeGolden pins the JSON stream chunks store: a change here is a
// storage change, and reaches every stream written from it.
func TestEncodeGolden(t *testing.T) {
	events := []struct {
		name string
		ev   Event
	}{
		{"run_finished", NewRunFinished("t1", "r1")},
		{"run_error", NewRunError(FailureOutputTruncated, "cut")},
		{"step_started", NewStepStarted("round")},
		{"step_finished", NewStepFinished("round")},
		{"text_start", NewTextMessageStart("m1")},
		{"text_content", NewTextMessageContent("m1", "hi")},
		{"text_end", NewTextMessageEnd("m1")},
		{"reasoning_start", NewReasoningStart("m1")},
		{"reasoning_msg_start", NewReasoningMessageStart("m1r")},
		{"reasoning_msg_content", NewReasoningMessageContent("m1r", "think")},
		{"reasoning_msg_end", NewReasoningMessageEnd("m1r")},
		{"reasoning_end", NewReasoningEnd("m1")},
		{"tool_start", NewToolCallStart("c1", "Read", "m1")},
		{"tool_args", NewToolCallArgs("c1", `{"p":1}`)},
		{"tool_end", NewToolCallEnd("c1")},
		{"tool_result", NewToolCallResult("m2", "c1", "ok")},
		{"custom", mustCustom(t, "tool_progress", map[string]int{"done": 1})},
		{"custom_empty", mustCustom(t, "replay_end", nil)},
		{"round_reset_0", RoundReset(0)},
		{"round_reset_3", RoundReset(3)},
		{"run_error_empty", NewRunError(FailureInternal, "")},
		{"tool_result_empty", NewToolCallResult("m2", "c1", "")},
		{"run_error_new_kind", NewRunError(FailureCreditsExhausted, "余额不足")},
		{"message_usage", mustCustom(t, MessageUsageName, MessageUsage{MessageID: "m1", Usage: Usage{Input: 10, CacheRead: 4, Output: 3, Total: 13}})},
		{"inbox_withdrawn", mustCustom(t, InboxWithdrawnName, []InboxEntry{{Item: "it_1", Seq: 2, Kind: InboxUserMessage, Key: "k"}})},
		{"activity_snapshot", mustActivity(t, "context_compaction", "context_compaction", map[string]any{"message_id": 42, "message_uid": "msg_keep"})},
	}
	var buf bytes.Buffer
	for _, c := range events {
		b, err := json.Marshal(c.ev)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		buf.WriteString(c.name + "\t" + string(b) + "\n")
		var back Event
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("%s: decode: %v", c.name, err)
		}
		if !reflect.DeepEqual(back, c.ev) {
			t.Errorf("%s: decode = %+v, want %+v", c.name, back, c.ev)
		}
	}
	golden := filepath.Join("testdata", "events.golden")
	if *update {
		if err := os.WriteFile(golden, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("encoding differs from %s:\ngot:\n%s\nwant:\n%s", golden, buf.Bytes(), want)
	}
}

func TestResetRound(t *testing.T) {
	cases := []struct {
		name  string
		ev    Event
		round int
		reset bool
	}{
		{"zero", RoundReset(0), 0, true},
		{"five", RoundReset(5), 5, true},
		{"other custom", mustCustom(t, "round_discard", map[string]int{"round": 1}), 0, false},
		{"not custom", NewTextMessageEnd("m"), 0, false},
		{"missing round", Event{Type: Custom, Name: RoundResetName, Value: json.RawMessage(`{}`)}, 0, false},
		{"bad value", Event{Type: Custom, Name: RoundResetName, Value: json.RawMessage(`1`)}, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, ok := ResetRound(c.ev)
			if r != c.round || ok != c.reset {
				t.Errorf("ResetRound = (%d, %v), want (%d, %v)", r, ok, c.round, c.reset)
			}
		})
	}
}

func TestNewCustomRejectsUnencodable(t *testing.T) {
	if _, err := NewCustom("x", make(chan int)); err == nil {
		t.Fatal("NewCustom(chan) succeeded")
	}
}

func TestAskUserQuestionJSON(t *testing.T) {
	exp := int64(30000)
	in := AskUserQuestion{
		QuestionID:  "q-123",
		ToolCallID:  "call-1",
		Status:      QuestionPending,
		Engaged:     true,
		ExpiresInMS: &exp,
		TimeoutMS:   60000,
		Prompt:      json.RawMessage(`{"kind":"mount"}`),
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"question_id":"q-123"`)) {
		t.Fatalf("missing question_id in %s", b)
	}
	var got AskUserQuestion
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("round-trip = %+v, want %+v", got, in)
	}
	// Empty QuestionID is omitted on the wire.
	empty := AskUserQuestion{ToolCallID: "call-1", Status: QuestionCancelled}
	b, err = json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("question_id")) {
		t.Fatalf("empty question_id was not omitted: %s", b)
	}
}

func TestImageFieldsAdditiveJSON(t *testing.T) {
	if got := ImageParamsOf(kernel.ImageParams{}); got != nil {
		t.Fatalf("ImageParamsOf(zero) = %+v, want nil", got)
	}
	params := ImageParamsOf(kernel.ImageParams{
		AspectRatio: "16:9",
		Resolution:  "2K",
		Quality:     "high",
		Background:  "opaque",
		N:           2,
	})
	b, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	wantParams := `{"aspectRatio":"16:9","resolution":"2K","quality":"high","background":"opaque","n":2}`
	if string(b) != wantParams {
		t.Fatalf("imageParams = %s, want %s", b, wantParams)
	}

	u := MessageUsage{MessageID: "m1", Usage: Usage{Input: 10, Total: 10, GeneratedImages: 3}}
	ub, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(ub, []byte(`"generated_images":3`)) {
		t.Fatalf("message_usage = %s, want generated_images", ub)
	}
	var gotUsage MessageUsage
	if err := json.Unmarshal(ub, &gotUsage); err != nil {
		t.Fatal(err)
	}
	if gotUsage != u {
		t.Fatalf("usage round-trip = %+v, want %+v", gotUsage, u)
	}

	meta := ToolResultMetadata{
		ToolCallID: "c1",
		ImageGen:   json.RawMessage(`{"model":"img-1"}`),
		Todo:       json.RawMessage(`{"action":"init","todos":[{"content":"Write tests","status":"in_progress"}]}`),
	}
	mb, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(mb, []byte(`"image_gen":{"model":"img-1"}`)) {
		t.Fatalf("tool_result_metadata = %s, want image_gen", mb)
	}
	if !bytes.Contains(mb, []byte(`"todo":{"action":"init","todos":[{"content":"Write tests","status":"in_progress"}]}`)) {
		t.Fatalf("tool_result_metadata = %s, want todo", mb)
	}
	var roundTrip ToolResultMetadata
	if err := json.Unmarshal(mb, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if string(roundTrip.Todo) != string(meta.Todo) {
		t.Fatalf("todo round-trip = %s, want %s", roundTrip.Todo, meta.Todo)
	}
	emptyMeta, err := json.Marshal(ToolResultMetadata{ToolCallID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{
		"image_gen", `"todo"`, `"tool_display"`, `"sandbox_locked"`,
		`"command"`, `"grep"`, `"glob"`, `"tree"`, `"delete"`, `"read"`, `"web_search"`, `"skill"`,
	} {
		if bytes.Contains(emptyMeta, []byte(omitted)) {
			t.Fatalf("empty metadata field %s was not omitted: %s", omitted, emptyMeta)
		}
	}
}

func TestToolResultMetadataDisplayAndSandboxLockedJSON(t *testing.T) {
	meta := ToolResultMetadata{
		ToolCallID:     "c2",
		BackgroundTask: json.RawMessage(`{"task_id":"ex_7","status":"running"}`),
		Command:        json.RawMessage(`{"exited":true,"exit_code":0}`),
		Grep:           json.RawMessage(`{"mode":"files_with_matches","num_files":1}`),
		Glob:           json.RawMessage(`{"files":["a.go"],"total":1}`),
		Tree:           json.RawMessage(`{"target":".","total":1}`),
		Delete:         json.RawMessage(`{"target":"tmp.txt"}`),
		Read:           json.RawMessage(`{"target":"a.go","start_line":1}`),
		WebSearch:      json.RawMessage(`{"query":"go","result_count":1}`),
		Skill:          json.RawMessage(`{"target":"pdf"}`),
		SandboxLocked:  true,
	}
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"tool_display"`)) {
		t.Fatalf("unexpected tool_display wrapper in %s", b)
	}
	for _, want := range []string{
		`"background_task":{"task_id":"ex_7","status":"running"}`,
		`"command":{"exited":true,"exit_code":0}`,
		`"grep":{"mode":"files_with_matches","num_files":1}`,
		`"glob":{"files":["a.go"],"total":1}`,
		`"tree":{"target":".","total":1}`,
		`"delete":{"target":"tmp.txt"}`,
		`"read":{"target":"a.go","start_line":1}`,
		`"web_search":{"query":"go","result_count":1}`,
		`"skill":{"target":"pdf"}`,
		`"sandbox_locked":true`,
	} {
		if !bytes.Contains(b, []byte(want)) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	var got ToolResultMetadata
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, meta) {
		t.Fatalf("round-trip = %+v, want %+v", got, meta)
	}
}

// The image_gen display names the model, prompt and parameters in the
// stored snake_case shape, and leaves out parameters a run did not set.
func TestImageGenDisplayJSON(t *testing.T) {
	for _, c := range []struct {
		name string
		in   ImageGen
		want string
	}{
		{"no parameters", ImageGen{Model: "img", Prompt: "fox"}, `{"model":"img","prompt":"fox"}`},
		{"parameters set", ImageGen{Model: "img", ModelName: "Img", Params: kernel.ImageParams{AspectRatio: "16:9", N: 2}, RevisedPrompt: "a fox"},
			`{"model":"img","model_name":"Img","params":{"aspect_ratio":"16:9","n":2},"revised_prompt":"a fox"}`},
	} {
		b, err := json.Marshal(c.in)
		if err != nil || string(b) != c.want {
			t.Fatalf("%s: %s, %v; want %s", c.name, b, err, c.want)
		}
	}
}

func TestCompactionStartedAndContextNoticeJSON(t *testing.T) {
	named := mustCustom(t, CompactionStartedName, CompactionStarted{MessageID: 12, UID: "n1"})
	b, err := json.Marshal(named)
	if err != nil {
		t.Fatal(err)
	}
	var got Event
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, named) {
		t.Fatalf("compaction_started round-trip = %+v, want %+v", got, named)
	}
	var cs CompactionStarted
	if err := json.Unmarshal(got.Value, &cs); err != nil || cs.MessageID != 12 || cs.UID != "n1" {
		t.Fatalf("compaction_started value = %+v, err=%v", cs, err)
	}

	unnamed := mustCustom(t, CompactionStartedName, CompactionStarted{MessageID: 7})
	if bytes.Contains(unnamed.Value, []byte("message_uid")) {
		t.Fatalf("empty message_uid was not omitted: %s", unnamed.Value)
	}

	noticeEv := mustCustom(t, ContextNoticeName, ContextNotice{
		ID:        "ctx:b1:5",
		Kind:      ContextNoticeSkillUpdate,
		AfterNo:   4,
		CreatedAt: "2026-12-07T00:00:00Z",
		Skills:    &SkillChanges{Added: []string{"alpha"}, Updated: []string{"beta"}, Removed: []string{"gamma"}},
		Text:      "<system-reminder>\nSkills updated\n</system-reminder>",
	})
	nb, err := json.Marshal(noticeEv)
	if err != nil {
		t.Fatal(err)
	}
	var gotNotice Event
	if err := json.Unmarshal(nb, &gotNotice); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotNotice, noticeEv) {
		t.Fatalf("context_notice round-trip = %+v, want %+v", gotNotice, noticeEv)
	}
	var cn ContextNotice
	if err := json.Unmarshal(gotNotice.Value, &cn); err != nil {
		t.Fatal(err)
	}
	if cn.ID != "ctx:b1:5" || cn.Kind != ContextNoticeSkillUpdate || cn.AfterNo != 4 ||
		cn.Skills == nil || len(cn.Skills.Added) != 1 || len(cn.Skills.Updated) != 1 || len(cn.Skills.Removed) != 1 {
		t.Fatalf("context_notice value = %+v", cn)
	}
}

func TestInboxEntryAttachmentsAndPartOrderJSON(t *testing.T) {
	in := InboxEntry{
		Item:      "it_mix",
		Seq:       3,
		Kind:      InboxUserMessage,
		Key:       "k-mix",
		MessageID: "inbox_3",
		Files:     []string{"image/png;u/o1/img1.png", "image/jpeg;u/o1/img2.jpg"},
		Attachments: []InboxAttachment{
			{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", MIMEType: "application/pdf", Size: 2048},
			{Key: "u/o1/file2.md", FileID: "f_md", Name: "file2.md", MIMEType: "text/markdown", Size: 512},
		},
		PartOrder: []string{"file", "image", "file", "image"},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var got InboxEntry
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("round-trip = %+v, want %+v", got, in)
	}

	plain, err := json.Marshal(InboxEntry{Item: "it_1", Seq: 1, Kind: InboxUserMessage})
	if err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{"attachments", "part_order"} {
		if bytes.Contains(plain, []byte(omitted)) {
			t.Fatalf("empty field %q was not omitted: %s", omitted, plain)
		}
	}
}
