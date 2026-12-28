package domain

import (
	"path"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
)

// Whatever a client sends as a path, an accepted one is a clean relative
// path: UTF-8, within the length limits, no empty, dot or control
// segments, so it can never leave the owner's space; and it is its own
// canonical form.
func FuzzParsePath(f *testing.F) {
	for _, s := range []string{"a", "a/b.txt", "", "/", "a//b", "a/./b", "a/../b", "../a", "a/", "/a",
		"a\x00b", "a\u0085b", "a\u202eb", "é/ü", "\xff", strings.Repeat("a/", 600), strings.Repeat("s", 256)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, err := ParsePath(s)
		dir, derr := ParseDir(s)
		if err != nil {
			if p != (Path{}) {
				t.Fatalf("ParsePath(%q) refused but returned %q", s, p)
			}
			return
		}
		if p.String() != s || len(s) > MaxPathLen || !utf8.ValidString(s) {
			t.Fatalf("ParsePath(%q) = %q", s, p)
		}
		for seg := range strings.SplitSeq(s, "/") {
			if seg == "" || seg == "." || seg == ".." || len(seg) > MaxSegmentLen || strings.ContainsFunc(seg, unicode.IsControl) {
				t.Fatalf("ParsePath(%q) accepted segment %q", s, seg)
			}
		}
		if p.IsRoot() || path.Clean(s) != s || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
			t.Fatalf("ParsePath(%q) is not a clean relative path", s)
		}
		if derr != nil || dir != p || !p.Within(dir) || !p.Within(Path{}) || strings.Contains(p.Base(), "/") {
			t.Fatalf("ParseDir(%q) = %q, %v; Base %q", s, dir, derr, p.Base())
		}
	})
}

// An attachment key is accepted only for the owner whose prefix it carries,
// as exactly the key that owner's object would have; a foreign or
// near-prefix owner is refused with one error.
func FuzzParseAttachmentKey(f *testing.F) {
	for _, s := range []string{"u/o1/files/abc", "u/o1/images/uploaded/abc.png", "u/o1/images/uploaded/abc.PNG",
		"u/o10/files/abc", "u/o1/files/../o2/files/abc", "u/o1/files/a/b", "u/o1/files/", "u/o1/images/uploaded/.png",
		"u/o1/files/abc\x00", "u/o1/files/a\\b", "/u/o1/files/abc", "u/o1/o/abc", "u/o1/files/abc.png"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, key string) {
		id, err := ParseAttachmentKey("o1", key)
		if err != nil {
			if err != ErrForbiddenKey || id != "" {
				t.Fatalf("ParseAttachmentKey(%q) = %q, %v; want ErrForbiddenKey", key, id, err)
			}
			return
		}
		if !SafeKey(key) || !strings.HasPrefix(key, OwnerPrefix("o1")) {
			t.Fatalf("ParseAttachmentKey(%q) accepted a key outside the owner's prefix or unsafe", key)
		}
		if _, err := ParseObjectID(string(id)); err != nil {
			t.Fatalf("ParseAttachmentKey(%q) returned the invalid id %q", key, id)
		}
		canonical := key == attachmentKey("o1", id, "")
		for _, ext := range imageExt {
			canonical = canonical || key == OwnerPrefix("o1")+imageDir+string(id)+ext
		}
		if !canonical {
			t.Fatalf("ParseAttachmentKey(%q) = %q, which is not the key of that object", key, id)
		}
		if _, err := ParseAttachmentKey("o2", key); err == nil {
			t.Fatalf("%q names an object of o2 as well", key)
		}
	})
}

// The key an owner's object has is accepted for that owner and returns that
// object; every other owner, a longer or shorter id sharing its leading
// characters included, is refused it.
func FuzzAttachmentKeyRoundTrip(f *testing.F) {
	f.Add("o1", "abc", "o10", true)
	f.Add("o10", "abc", "o1", false)
	f.Add("u", "a-b_C", "u-", true)
	f.Fuzz(func(t *testing.T, owner, id, other string, image bool) {
		o, oerr := kernel.ParseID[kernel.OwnerID](owner)
		x, xerr := kernel.ParseID[kernel.OwnerID](other)
		oid, ierr := ParseObjectID(id)
		if oerr != nil || xerr != nil || ierr != nil {
			return
		}
		mediaType := ""
		if image {
			mediaType = "image/png"
		}
		key := attachmentKey(o, oid, mediaType)
		got, err := ParseAttachmentKey(o, key)
		if err != nil || got != oid {
			t.Fatalf("ParseAttachmentKey(%q, %q) = %q, %v; want %q", o, key, got, err, oid)
		}
		if x != o {
			if _, err := ParseAttachmentKey(x, key); err == nil {
				t.Fatalf("owner %q was given the key %q of owner %q", x, key, o)
			}
		}
	})
}

// A cleaned file name is one safe segment: only [A-Za-z0-9._-], neither
// starting nor ending with '_' or '.', never '.', '..' or empty, no path
// separator, and cleaning it again changes nothing.
func FuzzSanitizeFilename(f *testing.F) {
	for _, s := range []string{"simple.txt", "../../etc/passwd", "..", "", "图片.png", `C:\dir\x.txt`, "a b", "_.x._", "a/b/", "\x00", "..a..", "report..pdf"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got := SanitizeFilename(name)
		if got == "" || got == "." || got == ".." || strings.ContainsAny(got, `/\`) {
			t.Fatalf("SanitizeFilename(%q) = %q", name, got)
		}
		for _, r := range got {
			if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '-' || r == '_') {
				t.Fatalf("SanitizeFilename(%q) = %q holds %q", name, got, r)
			}
		}
		if clean := CleanName(name); clean != "" && (strings.ContainsAny(clean[:1], "_.") || strings.ContainsAny(clean[len(clean)-1:], "_.")) {
			t.Fatalf("CleanName(%q) = %q starts or ends with a trimmed character", name, clean)
		}
		if again := SanitizeFilename(got); again != got {
			t.Fatalf("SanitizeFilename is not idempotent: %q -> %q -> %q", name, got, again)
		}
	})
}

// A File Space filename preserves Unicode while always yielding a valid,
// bounded single-segment Path that is idempotent under repeated cleaning.
func FuzzSpaceFilename(f *testing.F) {
	for _, s := range []string{
		"测试报告.pdf",
		"2026 年度总结 (一).md",
		".gitignore",
		`C:\中文\路径\文件.txt`,
		"../../etc/passwd",
		"",
		".",
		"..",
		"a\x00\xffb",
		strings.Repeat("中", 90) + ".pdf",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		got := SpaceFilename(name)
		if got == "" || len(got) > MaxSegmentLen || !utf8.ValidString(got) || strings.ContainsAny(got, `/\`) {
			t.Fatalf("SpaceFilename(%q) = %q", name, got)
		}
		if _, err := ParsePath(got); err != nil {
			t.Fatalf("ParsePath(SpaceFilename(%q) = %q) failed: %v", name, got, err)
		}
		if again := SpaceFilename(got); again != got {
			t.Fatalf("SpaceFilename is not idempotent: %q -> %q -> %q", name, got, again)
		}
	})
}

// Whatever owner, directory and name an upload carries, its key stays
// below the owner's prefix, without parent or empty segments, within the
// blob key limits.
func FuzzNamedKey(f *testing.F) {
	for _, s := range [][2]string{{"docs", "a.txt"}, {"../../x", "../y"}, {"a//b/./c", ""}, {strings.Repeat("d/", 300), strings.Repeat("n", 500) + ".png"}, {"é/ü", "图.png"}} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, dir, name string) {
		key := NamedKey("o1", dir, name)
		rest, ok := strings.CutPrefix(key, OwnerPrefix("o1"))
		if !ok || rest == "" || len(key) > maxBlobKeyLen || strings.HasSuffix(key, "/") || strings.Contains(key, "//") {
			t.Fatalf("NamedKey(%q, %q) = %q", dir, name, key)
		}
		for seg := range strings.SplitSeq(rest, "/") {
			if seg == "" || seg == "." || seg == ".." || len(seg) > maxBlobSegmentLen || strings.ContainsAny(seg, `\`) {
				t.Fatalf("NamedKey(%q, %q) = %q has segment %q", dir, name, key, seg)
			}
		}
	})
}
