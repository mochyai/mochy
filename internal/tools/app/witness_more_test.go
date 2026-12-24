//go:build darwin || linux

package app_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// A default Read cut short still refuses full-file Write (protecting the
// unread tail) while allowing exact-match Edit; an explicit ranged Read
// authorizes Write.
func TestTruncatedReadRefused(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	big := "header\n" + strings.Repeat("foo\n", 40_000)
	s.put(t, "f", big)
	w := &countingWorld{World: s.world}
	s.world = w
	o := s.call(t, app.ToolReadFile, args("file_path", "f"))
	if o.File == nil || !o.File.Truncated {
		t.Fatalf("default Read not marked truncated: %+v", o.File)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "bar")), true, domain.ErrTruncatedRead.Error())
	if w.count() != 0 || s.content(t, "f") != big {
		t.Fatal("refused Write wrote the file")
	}

	// Exact-match Edit is allowed after a truncated Read and still reports external changes.
	s.put(t, "f", big+"tail\n")
	ed := s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "header", "new_string", "HEADER"))
	wantText(t, ed, false, "has been updated successfully")
	wantText(t, ed, false, domain.FileChangedNote)
	if !strings.HasPrefix(s.content(t, "f"), "HEADER\nfoo\n") || !strings.HasSuffix(s.content(t, "f"), "tail\n") {
		t.Fatal("Edit after truncated Read did not preserve tail")
	}

	// Another truncated Read leaves Truncated=true as newest state; Write stays blocked until a ranged Read.
	o2 := s.call(t, app.ToolReadFile, args("file_path", "f"))
	if o2.File == nil || !o2.File.Truncated {
		t.Fatalf("second default Read not marked truncated: %+v", o2.File)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "bar")), true, domain.ErrTruncatedRead.Error())
	s.call(t, app.ToolReadFile, args("file_path", "f", "offset", 40_000, "limit", 1))
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "bar")), false, "has been updated")
}

// A default Read cut at the size limit marks Truncated=true: Write is refused,
// while Edit with replace_all succeeds.
func TestReadCutAtSizeLimit(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "wide", strings.Repeat(strings.Repeat("x", 99)+"\n", 2000))
	o := s.call(t, app.ToolReadFile, args("file_path", "wide"))
	if o.File == nil || !o.File.Truncated || len(text(o)) > domain.MaxReadContent+8<<10 || o.Spill != nil {
		t.Fatalf("truncated=%v len=%d spill=%v", o.File != nil && o.File.Truncated, len(text(o)), o.Spill)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "wide", "content", "overwrite\n")), true,
		domain.ErrTruncatedRead.Error())
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "wide", "old_string", "x", "new_string", "y", "replace_all", true)), false,
		"has been updated")
}

// Port of TestReadFile_RepeatedReadPointsBack.
func TestRepeatedReadPointsBack(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "dup.txt", "hello\n")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "dup.txt")), false, "1\thello")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "dup.txt")), false, domain.RepeatReadText)
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "dup.txt", "limit", 1)), false, "1\thello")
	s.put(t, "dup.txt", "changed\n")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "dup.txt", "limit", 1)), false, "1\tchanged")
}

// Ports TestReadEditRead_NotUnchanged and TestReadFile_UnchangedRepeat: a
// Read after the session's own Edit or Write of the same range gives the
// new content, never the repeat answer; an empty file read twice points
// back.
func TestReadAfterOwnWriteGivesNewContent(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f.txt", "alpha\nbeta\n")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "f.txt")), false, "1\talpha")
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f.txt", "old_string", "beta", "new_string", "gamma")), false, "has been updated")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "f.txt")), false, "2\tgamma")
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f.txt", "content", "delta\n")), false, "has been updated")
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "f.txt")), false, "1\tdelta")
	s.put(t, "empty.txt", "")
	s.call(t, app.ToolReadFile, args("file_path", "empty.txt"))
	wantText(t, s.call(t, app.ToolReadFile, args("file_path", "empty.txt")), false, domain.RepeatReadText)
}

// Port of TestFileSemanticsFailedWriteAndSuccessfulWriteWithoutStat: an
// unconfirmed write voids the baseline, even if the old content returns.
func TestUnconfirmedWriteVoidsBaseline(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "old")
	w := &countingWorld{World: s.world, failAfter: true}
	s.world = w
	s.call(t, app.ToolReadFile, args("file_path", "f"))
	o := s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "new"))
	wantText(t, o, true, "Write not confirmed for f; use Read to verify before retrying")
	if o.File == nil || !o.File.Invalid {
		t.Fatalf("unconfirmed write state = %+v", o.File)
	}
	s.put(t, "f", "old")
	w.failAfter = false
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "retry")), true, notRead)
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "old", "new_string", "x")), true, notRead)
	s.call(t, app.ToolReadFile, args("file_path", "f"))
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "new")), false, "has been updated")
}

// Port of TestFileSemanticsNotificationsReachModelWithoutAuthorizingWrite
// and TestFileSemanticsNoticeDoesNotChangeBaseline at the tools seam.
func TestChangeNoticeDoesNotAuthorise(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "old\nother\n")
	w := &countingWorld{World: s.world}
	s.world = w
	s.call(t, app.ToolReadFile, args("file_path", "f", "limit", 1))
	s.put(t, "f", "old\nexternal\n")
	files := tool.Collect(s.results)
	notices := s.e.cat.CheckFileChanges(testCtx(t), "owner", files)
	if len(notices) != 1 || !strings.Contains(notices[0].Text, "f: "+domain.FileChangedNote) ||
		!strings.Contains(notices[0].Text, "The changes are not shown here") {
		t.Fatalf("notices = %+v", notices)
	}
	baseline := files.States[0].Version
	s.results = append(s.results, tool.FileResult{Notices: notices})
	if again := s.e.cat.CheckFileChanges(testCtx(t), "owner", tool.Collect(s.results)); len(again) != 0 {
		t.Fatalf("notice repeated: %+v", again)
	}
	o := s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "replace"))
	wantText(t, o, true, "Not executed: File has been modified since read")
	if w.count() != 0 || tool.Collect(s.results).States[0].Version != baseline {
		t.Fatalf("writes = %d; baseline moved", w.count())
	}
}

// Port of TestEditFile_ConcurrentEditsPreserveBothChanges: two calls on
// one file in one process run one after the other, so both edits land.
// Both were handed the same witness, so the second sees the first's write
// as a change on disk.
func TestConcurrentEditsSerialise(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "c.txt", "first\nsecond\n")
	s.call(t, app.ToolReadFile, args("file_path", "c.txt"))
	started, release := make(chan struct{}, 4), make(chan struct{})
	w := &countingWorld{World: s.world, beforeRead: func() {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
	}}
	var invs []toolrt.Invocation
	for _, word := range []string{"first", "second"} {
		inv := s.e.inv(app.ToolEditFile, jsonArgs(args("file_path", "c.txt", "old_string", word, "new_string", strings.ToUpper(word))))
		inv.World, inv.Files = w, tool.Collect(s.results)
		invs = append(invs, inv)
	}
	var wg sync.WaitGroup
	outs := make([]toolrt.Outcome, 2)
	for i := range invs {
		wg.Go(func() { outs[i] = s.e.exec(t, invs[i]) })
		if i == 0 {
			<-started
		}
	}
	select {
	case <-started:
		t.Error("second edit entered while the first still held the file")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	for _, o := range outs {
		wantText(t, o, false, "has been updated")
	}
	wantOneChangedNote(t, outs)
	if got := s.content(t, "c.txt"); got != "FIRST\nSECOND\n" {
		t.Fatalf("content = %q", got)
	}
}

// Port of TestFileSemanticsExternalChanges (910e189 file_semantics_test.go:19):
// Write refuses a file changed after the model's Read, but an Edit whose
// old_string still matches applies to the current content and says the
// file changed and how; the edit is the new baseline, so a later Write
// succeeds.
func TestEditAfterExternalChangeApplies(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "target\nother\n")
	s.call(t, app.ToolReadFile, args("file_path", "f", "limit", 1))
	s.put(t, "f", "target\nTHIRD PARTY\n")
	for range 2 {
		o := s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "overwrite"))
		wantText(t, o, true, "Not executed")
	}
	o := s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "target", "new_string", "edited"))
	for _, want := range []string{"has been updated successfully", "changed on disk", "take it as the current state",
		"Here are the changes:\n@@ -1,2 +1,2 @@\n target\n-other\n+THIRD PARTY"} {
		wantText(t, o, false, want)
	}
	if strings.Contains(text(o), "file state is current") {
		t.Fatalf("an edit over an external change claims the state is current: %q", text(o))
	}
	if got := s.content(t, "f"); got != "edited\nTHIRD PARTY\n" {
		t.Fatalf("content = %q", got)
	}
	wantText(t, s.call(t, app.ToolWriteFile, args("file_path", "f", "content", "final")), false, "")
	if got := s.content(t, "f"); got != "final" {
		t.Fatalf("content = %q", got)
	}
}

// The changes are from the text the model last read or wrote: after its
// own Edit, a later external change shows against the edited text.
func TestEditChangesFromOwnWrite(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "a\nb\n")
	s.call(t, app.ToolReadFile, args("file_path", "f"))
	wantText(t, s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "a", "new_string", "A")), false, "file state is current")
	s.put(t, "f", "A\nb\nc\n")
	o := s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "b", "new_string", "B"))
	wantText(t, o, false, "Here are the changes:\n@@ -1,2 +1,3 @@\n A\n b\n+c")
}

// When the text of the model's baseline is not known here, as after
// another conversation read a newer version of the file in this process
// or after a restart, the notice says the changes are not shown.
func TestEditChangesOfUnknownBaseline(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "target\nold\n")
	s.call(t, app.ToolReadFile, args("file_path", "f"))
	s.put(t, "f", "target\nnew\n")
	other := &session{e: s.e, world: s.world}
	other.call(t, app.ToolReadFile, args("file_path", "f"))
	o := s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "target", "new_string", "edited"))
	wantText(t, o, false, "changed on disk")
	wantText(t, o, false, domain.ChangesNotShown)
	if strings.Contains(text(o), "Here are the changes") {
		t.Fatalf("changes shown from a text the model did not see: %q", text(o))
	}
}

// A file whose text is too large to diff says so; a file over DiffInputLimit
// omits baseline caching so changes are not shown; one whose bytes changed
// only in line endings gets no notice, its text being the same.
func TestEditChangesLargeAndLineEndings(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	med := "target\n" + strings.Repeat("x\n", domain.DiffInputLimit/4+1) // ~32KiB: cached, but seen+content > 64KiB
	s.put(t, "med", med)
	s.call(t, app.ToolReadFile, args("file_path", "med"))
	s.put(t, "med", med+"more\n")
	o := s.call(t, app.ToolEditFile, args("file_path", "med", "old_string", "target", "new_string", "edited"))
	wantText(t, o, false, "Here are the changes:\n[Diff too large to show. Use Read to inspect the current file.]")

	big := "target\n" + strings.Repeat(strings.Repeat("x", 63)+"\n", domain.DiffInputLimit/64+1) // >64KiB raw (baseline not cached), <120KiB rendered
	s.put(t, "big", big)
	s.call(t, app.ToolReadFile, args("file_path", "big"))
	s.put(t, "big", big+"more\n")
	o = s.call(t, app.ToolEditFile, args("file_path", "big", "old_string", "target", "new_string", "edited"))
	wantText(t, o, false, domain.ChangesNotShown)

	s.put(t, "crlf", "one\ntwo\n")
	s.call(t, app.ToolReadFile, args("file_path", "crlf"))
	s.put(t, "crlf", "one\r\ntwo\r\n")
	o = s.call(t, app.ToolEditFile, args("file_path", "crlf", "old_string", "one", "new_string", "ONE"))
	wantText(t, o, false, "has been updated successfully."+domain.FileStateCurrent)
	if got := s.content(t, "crlf"); got != "ONE\r\ntwo\r\n" {
		t.Fatalf("content = %q", got)
	}
}

// An Edit over an external change whose old_string no longer matches is
// not executed and still says the file changed.
func TestEditAfterExternalChangeNoMatch(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "f", "target\n")
	s.call(t, app.ToolReadFile, args("file_path", "f"))
	s.put(t, "f", "gone\n")
	o := s.call(t, app.ToolEditFile, args("file_path", "f", "old_string", "target", "new_string", "x"))
	wantText(t, o, true, "changed on disk")
	wantText(t, o, true, `Here are the changes:\n@@ -1,1 +1,1 @@\n-target\n+gone\nString: target`)
	if got := s.content(t, "f"); got != "gone\n" {
		t.Fatalf("content = %q", got)
	}
}

// wantOneChangedNote checks that of two Edits handed one witness, exactly
// the one that ran second reports the file changed on disk.
func wantOneChangedNote(t *testing.T, outs []toolrt.Outcome) {
	t.Helper()
	n := 0
	for _, o := range outs {
		if strings.Contains(text(o), domain.FileChangedNote) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d of %d edits report a change on disk, want 1", n, len(outs))
	}
}
