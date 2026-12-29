package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestParsePath(t *testing.T) {
	seg255 := strings.Repeat("s", MaxSegmentLen)
	long := strings.Repeat(strings.Repeat("a", 99)+"/", 10) + strings.Repeat("b", 24)
	tests := []struct {
		in string
		ok bool
	}{
		{"a", true},
		{"docs/readme.md", true},
		{".memory/notes.md", true},
		{"文件/é.txt", true},
		{"Case/Sensitive", true},
		{seg255, true},
		{long, true},
		{long + "x", false},
		{seg255 + "s", false},
		{"", false},
		{"/a", false},
		{"a/", false},
		{"a//b", false},
		{"./a", false},
		{"a/../b", false},
		{"a\x00b", false},
		{"a\nb", false},
		{"a\xff", false},
	}
	for _, tt := range tests {
		p, err := ParsePath(tt.in)
		if tt.ok && (err != nil || p.String() != tt.in) {
			t.Errorf("ParsePath(%q) = %q, %v; want ok", tt.in, p, err)
		}
		if !tt.ok && !errors.Is(err, ErrInvalidPath) {
			t.Errorf("ParsePath(%q) err = %v, want ErrInvalidPath", tt.in, err)
		}
	}
}

func TestParseDir(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"/", "", true},
		{"docs/", "docs", true},
		{"docs", "docs", true},
		{"docs//", "", false},
		{"../", "", false},
	}
	for _, tt := range tests {
		p, err := ParseDir(tt.in)
		if tt.ok != (err == nil) || p.String() != tt.want {
			t.Errorf("ParseDir(%q) = %q, %v; want %q ok=%v", tt.in, p, err, tt.want, tt.ok)
		}
	}
}

func TestPathWithinAndBase(t *testing.T) {
	p := mustPath(t, "skills/a/SKILL.md")
	tests := []struct {
		dir  string
		want bool
	}{
		{"", true}, {"skills", true}, {"skills/a", true}, {"skills/a/SKILL.md", true},
		{"skill", false}, {"skills/ab", false}, {"other", false},
	}
	for _, tt := range tests {
		d, err := ParseDir(tt.dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Within(d); got != tt.want {
			t.Errorf("Within(%q) = %v, want %v", tt.dir, got, tt.want)
		}
	}
	if p.Base() != "SKILL.md" || mustPath(t, "top").Base() != "top" {
		t.Errorf("Base wrong")
	}
}

func TestParseContentHash(t *testing.T) {
	h := HashOf([]byte("x"))
	got, err := ParseContentHash(h.String())
	if err != nil || got != h {
		t.Fatalf("round trip = %v, %v", got, err)
	}
	for _, bad := range []string{"", "ab", strings.Repeat("z", 64), h.String() + "00"} {
		if _, err := ParseContentHash(bad); !errors.Is(err, ErrInvalidDeclaration) {
			t.Errorf("ParseContentHash(%q) = %v, want ErrInvalidDeclaration", bad, err)
		}
	}
}

func TestObjectIDs(t *testing.T) {
	a, b := NewObjectID(), NewObjectID()
	if a == b {
		t.Fatal("two NewObjectID calls collided")
	}
	if _, err := ParseObjectID(string(a)); err != nil {
		t.Fatalf("NewObjectID %q does not parse: %v", a, err)
	}
	if _, err := ParseObjectID("a/b"); err == nil {
		t.Fatal("ParseObjectID accepted a slash")
	}
	if got := ObjectKey("own", "OID"); got != "u/own/o/OID" {
		t.Fatalf("ObjectKey = %q", got)
	}
}

func mustPath(t *testing.T, s string) Path {
	t.Helper()
	p, err := ParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSpaceFilename(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"测试报告.pdf", "测试报告.pdf"},
		{"2026 年度总结 (最终版).docx", "2026 年度总结 (最终版).docx"},
		{"无后缀说明", "无后缀说明"},
		{".gitignore", ".gitignore"},
		{`C:\资料\测试报告.pdf`, "测试报告.pdf"},
		{"../../中文/报告.md", "报告.md"},
		{"目录/测试.txt/", "测试.txt"},
		{"  中文 空格.txt  ", "中文 空格.txt"},
		{"报告\x00\n\xff.txt", "报告___.txt"},
		{"", "file"},
		{"   ", "file"},
		{".", "file"},
		{"..", "file"},
		{"///", "file"},
	}
	for _, tt := range tests {
		if got := NormalizeSpaceFilename(tt.in); got != tt.want {
			t.Errorf("NormalizeSpaceFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if got := SpaceFilename(tt.in); got != tt.want {
			t.Errorf("SpaceFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if _, err := ParsePath(SpaceFilename(tt.in)); err != nil {
			t.Errorf("ParsePath(SpaceFilename(%q)) failed: %v", tt.in, err)
		}
	}

	// SpaceFilenameInDir at root inserts suffixes before short extensions while
	// keeping dotfiles intact and respecting MaxSegmentLen on UTF-8 boundaries.
	if got, err := SpaceFilenameInDir(Path{}, "测试报告.pdf", " (1)"); err != nil || got != "测试报告 (1).pdf" {
		t.Fatalf("SpaceFilenameInDir(root, zh pdf) = %q, %v", got, err)
	}
	if got, err := SpaceFilenameInDir(Path{}, ".gitignore", " (1)"); err != nil || got != ".gitignore (1)" {
		t.Fatalf("SpaceFilenameInDir(root, dotfile) = %q, %v", got, err)
	}
	longWithSuffix, err := SpaceFilenameInDir(Path{}, strings.Repeat("中", 90)+".pdf", " (1)")
	if err != nil || len(longWithSuffix) > MaxSegmentLen || !strings.HasSuffix(longWithSuffix, " (1).pdf") {
		t.Fatalf("SpaceFilenameInDir(root, long zh pdf) = %q (len=%d, err=%v)", longWithSuffix, len(longWithSuffix), err)
	}
	if _, err := ParsePath(longWithSuffix); err != nil {
		t.Fatalf("ParsePath(%q): %v", longWithSuffix, err)
	}

	// Oversized Chinese filename preserves extension and truncates on a UTF-8 boundary.
	longPDF := strings.Repeat("中", 90) + ".pdf"
	gotPDF := SpaceFilename(longPDF)
	if len(gotPDF) > MaxSegmentLen || !strings.HasSuffix(gotPDF, ".pdf") {
		t.Fatalf("SpaceFilename(longPDF) = %q (len=%d)", gotPDF, len(gotPDF))
	}
	if _, err := ParsePath(gotPDF); err != nil {
		t.Fatalf("ParsePath(%q): %v", gotPDF, err)
	}

	longNoExt := strings.Repeat("文", 90)
	gotNoExt := SpaceFilename(longNoExt)
	if len(gotNoExt) > MaxSegmentLen || len(gotNoExt) == 0 {
		t.Fatalf("SpaceFilename(longNoExt) = %q (len=%d)", gotNoExt, len(gotNoExt))
	}
	if _, err := ParsePath(gotNoExt); err != nil {
		t.Fatalf("ParsePath(%q): %v", gotNoExt, err)
	}

	// NormalizeSpaceFilename keeps oversized names untruncated so ParsePath rejects them.
	for _, oversized := range []string{
		strings.Repeat("a", 252) + ".txt",
		strings.Repeat("中", 85) + ".pdf",
	} {
		got := NormalizeSpaceFilename(oversized)
		if got != oversized {
			t.Fatalf("NormalizeSpaceFilename(len=%d) = %q (len=%d), want unchanged", len(oversized), got, len(got))
		}
		if _, err := ParsePath(got); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("ParsePath(NormalizeSpaceFilename(len=%d)) = %v, want ErrInvalidPath", len(oversized), err)
		}
	}
}

func TestSpaceFilenameInDir(t *testing.T) {
	// Build a ~900-byte Chinese directory path (4 segments * 75 chars * 3 bytes + 3 slashes = 903B).
	seg := strings.Repeat("目", 75) // 225B
	deepDir := mustPath(t, strings.Join([]string{seg, seg, seg, seg}, "/"))
	if len(deepDir.String()) != 903 {
		t.Fatalf("deepDir len = %d, want 903", len(deepDir.String()))
	}
	name40 := strings.Repeat("文", 40) + ".txt" // 124B; 903 + 1 + 124 = 1028B > 1024B
	for _, suffix := range []string{"", " (1)", " (2)", "-" + string(NewObjectID())} {
		got, err := SpaceFilenameInDir(deepDir, name40, suffix)
		if err != nil {
			t.Fatalf("SpaceFilenameInDir(deepDir, %q) err = %v", suffix, err)
		}
		full := deepDir.String() + "/" + got
		if len(full) > MaxPathLen {
			t.Fatalf("full path len %d > %d (%q)", len(full), MaxPathLen, full)
		}
		if _, err := ParsePath(full); err != nil {
			t.Fatalf("ParsePath(%q): %v", full, err)
		}
		if !strings.HasSuffix(got, suffix+".txt") {
			t.Fatalf("got %q, want suffix %q + .txt", got, suffix)
		}
	}

	// When extension + suffix does not fit in remaining budget, drop extension cleanly.
	tightDir := mustPath(t, strings.Repeat(strings.Repeat("a", 250)+"/", 4)+strings.Repeat("b", 13)) // 1017B -> 6B left
	gotNoExt, err := SpaceFilenameInDir(tightDir, "report.txt", " (1)")
	if err != nil {
		t.Fatalf("SpaceFilenameInDir(tightDir) err = %v", err)
	}
	if len(tightDir.String())+1+len(gotNoExt) > MaxPathLen || !strings.HasSuffix(gotNoExt, " (1)") {
		t.Fatalf("gotNoExt = %q (total=%d)", gotNoExt, len(tightDir.String())+1+len(gotNoExt))
	}

	// Multi-byte stem that cannot fit even 1 rune falls back to truncated "file".
	tinyDir := mustPath(t, strings.Repeat(strings.Repeat("a", 250)+"/", 4)+strings.Repeat("b", 17)) // 1021B -> 2B left
	gotFallback, err := SpaceFilenameInDir(tinyDir, "中", "")
	if err != nil || gotFallback != "fi" {
		t.Fatalf("SpaceFilenameInDir(tinyDir, 中) = %q, %v; want fi, nil", gotFallback, err)
	}

	// Suffix >= remaining budget returns ErrInvalidPath.
	if _, err := SpaceFilenameInDir(tinyDir, "a.txt", " (1)"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("SpaceFilenameInDir(tinyDir, suffix too large) = %v, want ErrInvalidPath", err)
	}
}
