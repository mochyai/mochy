package domain

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
)

var okTraits = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: "fs"}

func TestValidName(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"Shell", true},
		{"a", true},
		{"read_file2", true},
		{"", false},
		{"1abc", false},
		{"_x", false},
		{"has-dash", false},
		{"a" + string(make([]byte, 64)), false},
		{"A123456789012345678901234567890123456789012345678901234567890123", true},
		{"A1234567890123456789012345678901234567890123456789012345678901234", false},
	} {
		if got := ValidName(tc.name); got != tc.ok {
			t.Errorf("ValidName(%q) = %v, want %v", tc.name, got, tc.ok)
		}
	}
}

func TestRegister(t *testing.T) {
	yieldable := okTraits
	yieldable.Yieldable = tool.Yes
	for _, tc := range []struct {
		name   string
		tool   string
		traits tool.Traits
		shape  ToolShape
		want   error
	}{
		{"ok", "Read", okTraits, ToolShape{}, nil},
		{"bad name", "bad name", okTraits, ToolShape{}, ErrInvalidToolName},
		{"duplicate", "Dup", okTraits, ToolShape{}, ErrDuplicateTool},
		{"idempotent unset", "A", tool.Traits{Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: "g"}, ToolShape{}, ErrTraitsUndeclared},
		{"yieldable unset", "B", tool.Traits{Idempotent: tool.No, ConcurrentSafe: tool.Yes, Group: "g"}, ToolShape{}, ErrTraitsUndeclared},
		{"concurrent safe unset", "G", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, Group: "g"}, ToolShape{}, ErrTraitsUndeclared},
		{"group empty", "C", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No}, ToolShape{}, ErrTraitsUndeclared},
		{"yieldable intent", "D", yieldable, ToolShape{Intent: true}, ErrToolShape},
		{"yieldable runs", "E", yieldable, ToolShape{}, nil},
		{"intent not yieldable", "F", okTraits, ToolShape{Intent: true}, nil},
		{"question concurrent safe", "H", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferQuestion, Group: "g"}, ToolShape{Intent: true}, ErrToolShape},
		{"question serial", "I", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Defers: tool.DeferQuestion, Group: "g"}, ToolShape{Intent: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry[string]()
			if err := r.Register("Dup", "", okTraits, ToolShape{}); err != nil {
				t.Fatal(err)
			}
			err := r.Register(tc.tool, "info", tc.traits, tc.shape)
			if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
				t.Fatalf("Register = %v, want %v", err, tc.want)
			}
			e, ok := r.Lookup(tc.tool)
			if tc.want == nil && (!ok || e.Info != "info" || e.Shape != tc.shape) {
				t.Fatalf("Lookup = %+v, %v", e, ok)
			}
		})
	}
}

func TestFreeze(t *testing.T) {
	r := NewRegistry[int]()
	if err := r.Register("A", 1, okTraits, ToolShape{}); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	if err := r.Register("B", 2, okTraits, ToolShape{}); !errors.Is(err, ErrRegistryFrozen) {
		t.Fatalf("Register after Freeze = %v, want ErrRegistryFrozen", err)
	}
	if err := r.Register("A", 1, okTraits, ToolShape{}); !errors.Is(err, ErrDuplicateTool) {
		t.Fatalf("duplicate after Freeze = %v, want ErrDuplicateTool", err)
	}
	if _, ok := r.Lookup("A"); !ok {
		t.Fatal("frozen registry lost A")
	}
	if _, ok := r.Lookup("B"); ok {
		t.Fatal("frozen registry gained B")
	}
}

func TestCallNeedsWorld(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool string
		args string
		want bool
	}{
		{"space path", ToolRead, `{"file_path":"space:/notes.txt"}`, false},
		{"space nested", ToolRead, `{"file_path":"space:/a/b/c.md"}`, false},
		{"space root", ToolRead, `{"file_path":"space:/"}`, false},
		{"attachment", ToolRead, `{"file_path":"attachment:/n1/0"}`, false},
		// The tool refuses these before reaching any World.
		{"retired files scheme", ToolRead, `{"file_path":"files://notes.txt"}`, false},
		{"unknown scheme", ToolRead, `{"file_path":"notes:v2.md"}`, false},
		{"malformed space", ToolRead, `{"file_path":"space://notes.txt"}`, false},
		{"local with colon", ToolRead, `{"file_path":"./notes:v2.md"}`, true},
		{"windows drive", ToolRead, `{"file_path":"C:/Users/a.txt"}`, true},
		{"local absolute", ToolRead, `{"file_path":"/src/a.go"}`, true},
		{"local relative", ToolRead, `{"file_path":"src/a.go"}`, true},
		{"empty path", ToolRead, `{"file_path":""}`, true},
		{"empty args", ToolRead, ``, true},
		{"malformed json", ToolRead, `{bad`, true},
		{"write space", ToolWrite, `{"file_path":"space:/a.md","content":"x"}`, false},
		{"write local", ToolWrite, `{"file_path":"/a.md","content":"x"}`, true},
		{"edit space", ToolEdit, `{"file_path":"space:/a.md","old_string":"a","new_string":"b"}`, false},
		{"edit local", ToolEdit, `{"file_path":"a.md","old_string":"a","new_string":"b"}`, true},
		{"glob space pattern", ToolGlob, `{"pattern":"space:/**/*.md"}`, false},
		{"glob space path", ToolGlob, `{"pattern":"*.md","path":"space:/docs"}`, false},
		{"glob local", ToolGlob, `{"pattern":"**/*.go"}`, true},
		{"glob local path", ToolGlob, `{"pattern":"*.go","path":"src"}`, true},
		{"glob retired path", ToolGlob, `{"pattern":"*.go","path":"files://a"}`, false},
		{"glob malformed json", ToolGlob, `{bad`, true},
		{"grep local", ToolGrep, `{"pattern":"a","path":"/src"}`, true},
		{"grep default cwd", ToolGrep, `{"pattern":"a"}`, true},
		{"grep attachment", ToolGrep, `{"pattern":"a","path":"attachment:/n1/0"}`, false},
		{"grep space", ToolGrep, `{"pattern":"a","path":"space:/docs"}`, false},
		{"tree default cwd", ToolTree, `{}`, true},
		{"tree local", ToolTree, `{"path":"src","depth":1}`, true},
		{"tree space root", ToolTree, `{"path":"space:/"}`, false},
		{"tree space subdir", ToolTree, `{"path":"space:/docs","depth":2}`, false},
		{"tree attachment", ToolTree, `{"path":"attachment:/n1/0"}`, false},
		{"tree malformed json", ToolTree, `{bad`, true},
		{"other tool", "CustomTool", `{"path":"/src"}`, false},
		{"copy space to space", ToolCopy, `{"source":"space:/a.txt","dest":"space:/b.txt"}`, false},
		{"copy attachment to space", ToolCopy, `{"source":"attachment:/n1/0","dest":"space:/out.pdf"}`, false},
		{"copy attachment to local", ToolCopy, `{"source":"attachment:/n1/0","dest":"/work/out.pdf"}`, true},
		{"copy space to local", ToolCopy, `{"source":"space:/a.txt","dest":"/work/a.txt"}`, true},
		{"copy local to space", ToolCopy, `{"source":"/work/a.txt","dest":"space:/a.txt"}`, true},
		{"copy local to local", ToolCopy, `{"source":"/work/a.txt","dest":"/work/b.txt"}`, true},
		{"copy empty source", ToolCopy, `{"source":"","dest":"/work/b.txt"}`, false},
		{"copy empty dest", ToolCopy, `{"source":"/work/a.txt","dest":""}`, false},
		{"copy invalid scheme", ToolCopy, `{"source":"files://a","dest":"/work/b.txt"}`, false},
		{"copy malformed json", ToolCopy, `{bad`, true},
		{"move space to space", ToolMove, `{"source":"space:/a.txt","dest":"space:/b.txt"}`, false},
		{"move local to local", ToolMove, `{"source":"/work/a.txt","dest":"/work/b.txt"}`, true},
		{"move malformed json", ToolMove, `{bad`, true},
		{"file info", ToolFileInfo, `{"path":"space:/a.txt"}`, false},
		{"retired file download link", ToolFileDownloadLink, `{"path":"space:/a.txt"}`, false},
		// Monitor runs its check command in the World; without one it only
		// wakes the conversation.
		{"monitor command", ToolMonitor, `{"description":"d","prompt":"p","interval_ms":60000,"command":"true"}`, true},
		{"monitor padded command", ToolMonitor, `{"command":"  make check  "}`, true},
		{"monitor no command", ToolMonitor, `{"description":"d","prompt":"p","at":"2026-12-05T09:00:00Z"}`, false},
		{"monitor blank command", ToolMonitor, `{"command":" \t\n "}`, false},
		{"monitor null command", ToolMonitor, `{"command":null}`, false},
		{"monitor empty args", ToolMonitor, ``, false},
		{"monitor malformed json", ToolMonitor, `{bad`, true},
		{"monitor command not a string", ToolMonitor, `{"command":5}`, true},
		{"monitor list", ToolMonitorList, `{}`, false},
		{"monitor name case", "monitor", `{"command":"true"}`, false},
		{"exec_command left to traits", ToolExecCommand, `{"cmd":"true"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CallNeedsWorld(tc.tool, tc.args); got != tc.want {
				t.Fatalf("CallNeedsWorld(%s, %q) = %v, want %v", tc.tool, tc.args, got, tc.want)
			}
		})
	}
}
