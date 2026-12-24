//go:build darwin || linux

package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

const notRead = "Not executed: file has not been read yet. Read it first before writing to it"

func args(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

// Without a FileState in context, Edit and Write on an existing file still
// preserve CRLF, guard write-back with IfVersion against concurrent changes,
// omit external-change notices, and return a fresh FileState baseline so later
// external edits are detected.
func TestUnreadEditAndWriteEstablishGuardedBaseline(t *testing.T) {
	t.Parallel()
	t.Run("edit", func(t *testing.T) {
		s := newSession(t)
		s.put(t, "f.txt", "old\r\nkeep\r\n")
		w := &countingWorld{World: s.world}
		s.world = w

		// Concurrent change between readRaw and Write is caught by IfVersion(v).
		w.beforeWrite = func() {
			w.mu.Lock()
			w.beforeWrite = nil
			w.mu.Unlock()
			s.put(t, "f.txt", "raced\r\nkeep\r\n")
		}
		wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "old", "new_string", "new")),
			true, domain.ErrModifiedSinceRead.Error())
		if got := s.content(t, "f.txt"); got != "raced\r\nkeep\r\n" {
			t.Fatalf("raced unread Edit clobbered disk: %q", got)
		}

		// Clean unread Edit succeeds, keeps CRLF, omits ChangedNotice, and returns a baseline.
		ed := s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "raced", "new_string", "edited"))
		wantText(t, ed, false, "has been updated successfully."+domain.FileStateCurrent)
		if strings.Contains(text(ed), domain.FileChangedNote) {
			t.Fatalf("unread Edit emitted bogus external-change note: %q", text(ed))
		}
		if ed.File == nil || ed.File.Invalid || ed.File.Truncated || ed.File.Version == "" {
			t.Fatalf("unread Edit FileState = %+v", ed.File)
		}
		if got := s.content(t, "f.txt"); got != "edited\r\nkeep\r\n" {
			t.Fatalf("content = %q", got)
		}

		// Because unread Edit returned a baseline, a subsequent external edit blocks Write.
		s.put(t, "f.txt", "external\r\nkeep\r\n")
		wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f.txt", "content", "clobber\n")),
			true, domain.ErrModifiedSinceRead.Error())
	})

	t.Run("write", func(t *testing.T) {
		s := newSession(t)
		s.put(t, "f.txt", "one\r\ntwo\r\n")
		w := &countingWorld{World: s.world}
		s.world = w

		// Unread no-op Write does not touch disk and still establishes a baseline.
		noop := s.call(t, app.ToolWriteFile, args("file_path", "f.txt", "content", "one\ntwo\n"))
		wantExact(t, noop, false, domain.NoChangesText("f.txt"))
		if w.count() != 0 || noop.File == nil || noop.File.Version == "" {
			t.Fatalf("unread no-op writes=%d FileState=%+v", w.count(), noop.File)
		}
		s.put(t, "f.txt", "external\r\ntwo\r\n")
		wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f.txt", "content", "stale\n")),
			true, domain.ErrModifiedSinceRead.Error())

		// Fresh unread file: concurrent write race is rejected by IfVersion(v), then clean overwrite preserves CRLF.
		s.put(t, "g.txt", "alpha\r\nbeta\r\n")
		w.beforeWrite = func() {
			w.mu.Lock()
			w.beforeWrite = nil
			w.mu.Unlock()
			s.put(t, "g.txt", "winner\r\nbeta\r\n")
		}
		wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "g.txt", "content", "loser\n")),
			true, domain.ErrModifiedSinceRead.Error())
		if got := s.content(t, "g.txt"); got != "winner\r\nbeta\r\n" {
			t.Fatalf("raced unread Write clobbered disk: %q", got)
		}

		wr := s.call(t, app.ToolWriteFile, args("file_path", "g.txt", "content", "gamma\ndelta\n"))
		wantExact(t, wr, false, "The file g.txt has been updated successfully."+domain.FileStateCurrent)
		if wr.File == nil || wr.File.Invalid || wr.File.Truncated || wr.File.Version == "" {
			t.Fatalf("unread Write FileState = %+v", wr.File)
		}
		if got := s.content(t, "g.txt"); got != "gamma\r\ndelta\r\n" {
			t.Fatalf("CRLF not preserved on unread Write: %q", got)
		}

		// Unread binary, UTF-16, and image paths are refused so plain text never
		// blindly overwrites non-text files.
		for _, tc := range []struct{ name, raw string }{
			{"bin.dat", "hdr\x00payload"},
			{"utf16.txt", "\xff\xfeh\x00i\x00"},
			{"icon.gif", "GIF89a..."},
		} {
			s.put(t, tc.name, tc.raw)
			wantText(t, s.call(t, app.ToolWriteFile, args("file_path", tc.name, "content", "clobber")), true, notRead)
			if got := s.content(t, tc.name); got != tc.raw {
				t.Fatalf("unread non-text %s was modified: %q", tc.name, got)
			}
		}

		// When the file changes between Stat and readRaw, validateWrite receives
		// the OldSize matching the readRaw snapshot and CAS version.
		s.put(t, "skew.txt", strings.Repeat("x", 20_000))
		w.beforeRead = func() {
			w.mu.Lock()
			w.beforeRead = nil
			w.mu.Unlock()
			s.put(t, "skew.txt", "compact\n")
		}
		var gotEv toolrt.WriteValidation
		inv := s.e.inv(app.ToolWriteFile, jsonArgs(args("file_path", "skew.txt", "content", "updated\n")))
		inv.World = w
		inv.Files = tool.Collect(s.results)
		inv.PathPolicy = &toolrt.PathPolicy{
			ValidateWrite: func(_ context.Context, ev toolrt.WriteValidation) (string, error) {
				gotEv = ev
				return "", nil
			},
		}
		skewOut := s.e.exec(t, inv)
		wantText(t, skewOut, false, "has been updated successfully.")
		if !gotEv.OldExists || gotEv.OldSize != int64(len("compact\n")) || string(gotEv.OldData) != "compact\n" {
			t.Fatalf("WriteValidation after Stat/Read skew = (%v, %d, %q), want (true, %d, %q)",
				gotEv.OldExists, gotEv.OldSize, string(gotEv.OldData), len("compact\n"), "compact\n")
		}
	})
}

// A missing file is created with no witness; the create is a baseline.
func TestCreateNeedsNoRead(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "d/new.txt", "content", "a\n")), false,
		"File created successfully at: d/new.txt"+domain.FileStateCurrent)
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "d/new.txt", "old_string", "a", "new_string", "b")), false, "has been updated")
	if got := s.content(t, "d/new.txt"); got != "b\n" {
		t.Fatalf("content = %q", got)
	}
}

// Port of TestFileReadWitnessSupportsReadEditReadEdit and the chained-edit
// rule: a successful write is a baseline, so edits chain without a reread.
func TestEditsChain(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f.txt", "first\nsecond\n")
	s.call(t, app.ToolReadFile, args("file_path", "f.txt", "limit", 1))
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "first", "new_string", "FIRST")), false, domain.FileStateCurrent)
	s.call(t, app.ToolReadFile, args("file_path", "f.txt", "limit", 1))
	s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "FIRST", "new_string", "changed"))
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "second", "new_string", "2")), false, "has been updated")
	if got := s.content(t, "f.txt"); got != "changed\n2\n" {
		t.Fatalf("content = %q", got)
	}
}

// Port of TestEditFile_PartialReadAllowsAllTargets: ranges do not decide
// eligibility (M39), so a partial Read authorises any target.
func TestPartialReadAllowsAllTargets(t *testing.T) {
	t.Parallel()
	for _, all := range []bool{false, true} {
		s := newSession(t)
		s.put(t, "p.txt", "seen\nunseen\nseen\n")
		w := &countingWorld{World: s.world}
		s.world = w
		s.call(t, app.ToolReadFile, args("file_path", "p.txt", "limit", 1))
		old := "unseen"
		if all {
			old = "seen"
		}
		wantText(t, s.call(t, app.ToolEditFile, args("file_path", "p.txt", "old_string", old, "new_string", "changed", "replace_all", all)), false, "updated")
		if w.count() != 1 {
			t.Fatalf("replace_all=%v: %d writes", all, w.count())
		}
	}
}

// After context compaction clears earlier FileStates, Delete still requires a
// fresh Read, whereas Edit and Write proceed against the current version and
// establish a new baseline without bogus external-change notes.
func TestCompactedContextAllowsEditAndWriteWhileGuardingDelete(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f.txt", "first\nsecond\n")
	s.call(t, app.ToolReadFile, args("file_path", "f.txt"))
	s.forget()
	s.put(t, "f.txt", "first\nexternal\n")

	del := s.call(t, app.ToolDeleteFile, args("file_path", "f.txt"))
	wantText(t, del, true, notRead)
	if !strings.Contains(text(del), "context compaction") {
		t.Fatalf("Delete after compaction = %q", text(del))
	}

	ed := s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "first", "new_string", "FIRST"))
	wantText(t, ed, false, "has been updated successfully."+domain.FileStateCurrent)
	if strings.Contains(text(ed), domain.FileChangedNote) || ed.File == nil || ed.File.Version == "" {
		t.Fatalf("Edit after compaction = %q, FileState = %+v", text(ed), ed.File)
	}
	if got := s.content(t, "f.txt"); got != "FIRST\nexternal\n" {
		t.Fatalf("content = %q", got)
	}

	s.forget()
	wr := s.call(t, app.ToolWriteFile, args("file_path", "f.txt", "content", "rewritten\n"))
	wantExact(t, wr, false, "The file f.txt has been updated successfully."+domain.FileStateCurrent)
	if wr.File == nil || wr.File.Version == "" || s.content(t, "f.txt") != "rewritten\n" {
		t.Fatalf("Write after compaction FileState=%+v content=%q", wr.File, s.content(t, "f.txt"))
	}
}
