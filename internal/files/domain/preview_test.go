package domain

import (
	"strings"
	"testing"
)

// Port of internal/api/file_preview_test.go::
// TestSniffPreview_TextEncodingAndSpoofing, with the image magic and the
// spoofed names.
func TestSniffPreview(t *testing.T) {
	gb18030 := []byte{0xd6, 0xd0, 0xce, 0xc4}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	for _, tc := range []struct {
		name   string
		sample []byte
		want   Preview
	}{
		{"notes.txt", gb18030, Preview{PreviewText, "text/plain; charset=gb18030", true}},
		{"README.md", gb18030, Preview{PreviewMarkdown, "text/markdown; charset=gb18030", true}},
		{"README.md", []byte("# hi"), Preview{PreviewMarkdown, "text/markdown; charset=utf-8", true}},
		{"fake.txt", []byte{'a', 0, 'b'}, unsupported},
		{"fake.png", []byte{'a', 0, 'b'}, unsupported},
		{"fake.pdf", []byte{'a', 0, 'b'}, unsupported},
		{"fake.png", []byte("just text"), unsupported},
		{"payload.svg", []byte("<svg><script>alert(1)</script></svg>"), Preview{PreviewText, "text/plain; charset=utf-8", true}},
		// The sniffer reads an SVG as text: it is never served as an image.
		{"noext", []byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"), Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"shot.bin", png, Preview{PreviewImage, "image/png", true}},
		{"doc", []byte("%PDF-1.7\n"), Preview{PreviewPDF, "application/pdf", true}},
		{"data", []byte(`{"a":1}`), Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"empty.txt", nil, Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"gbk-noext", gb18030, unsupported},
	} {
		if got := SniffPreview(tc.name, tc.sample); got != tc.want {
			t.Errorf("SniffPreview(%q, %q) = %+v, want %+v", tc.name, tc.sample, got, tc.want)
		}
	}
}

func TestPreviewFromName(t *testing.T) {
	for name, want := range map[string]PreviewKind{"a.MD": PreviewMarkdown, "a.jpeg": PreviewImage, "a.pdf": PreviewPDF,
		"a.svg": PreviewText, "Makefile": PreviewUnsupported, "a.tar.gz": PreviewUnsupported} {
		if got := PreviewFromName(name).Kind; got != want {
			t.Errorf("PreviewFromName(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestSniffPreviewUTF8Boundary(t *testing.T) {
	// Pure 3-byte Chinese text >512 bytes: byte 512 falls mid-rune, completed by SniffBytes (515).
	zh := []byte(strings.Repeat("中", 200))[:SniffBytes]
	// UTF-8 BOM + Chinese >512 bytes: byte 512 falls mid-rune, completed by SniffBytes.
	bomZh := append([]byte{0xEF, 0xBB, 0xBF}, []byte(strings.Repeat("中", 200))...)[:SniffBytes]
	// 4-byte emoji starting at index 511 spans bytes 511..514 (worst-case 3-byte lookahead).
	emoji := append([]byte(strings.Repeat("a", 511)), []byte("😀rest")...)[:SniffBytes]
	// Exact 512-byte complete GB18030 file: 510 ASCII bytes + 0xE4 0xB8 ("涓").
	exact512GB18030 := append([]byte(strings.Repeat("a", 510)), 0xE4, 0xB8)
	// >512-byte GB18030 file straddling byte 512: 511 ASCII + "中文" (D6 D0 CE C4).
	straddleGB18030 := append([]byte(strings.Repeat("a", 511)), 0xD6, 0xD0, 0xCE, 0xC4)[:SniffBytes]
	// Short truncated UTF-8 sequence is genuinely non-UTF-8.
	shortTruncated := []byte("中文")[:5]

	for _, tc := range []struct {
		label  string
		name   string
		sample []byte
		want   Preview
	}{
		{"zh markdown", "中文文档.md", zh, Preview{PreviewMarkdown, "text/markdown; charset=utf-8", true}},
		{"zh txt", "说明.txt", zh, Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"zh extensionless", "无后缀说明", zh, Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"bom zh markdown", "带BOM.md", bomZh, Preview{PreviewMarkdown, "text/markdown; charset=utf-8", true}},
		{"emoji straddling 512 txt", "emoji.txt", emoji, Preview{PreviewText, "text/plain; charset=utf-8", true}},
		{"exact 512 complete gb18030 txt", "exact512.txt", exact512GB18030, Preview{PreviewText, "text/plain; charset=gb18030", true}},
		{"exact 512 complete gb18030 extensionless", "exact512", exact512GB18030, unsupported},
		{"straddling 512 gb18030 txt", "straddle.txt", straddleGB18030, Preview{PreviewText, "text/plain; charset=gb18030", true}},
		{"straddling 512 gb18030 extensionless", "straddle", straddleGB18030, unsupported},
		{"short truncated txt", "short.txt", shortTruncated, Preview{PreviewText, "text/plain; charset=gb18030", true}},
		{"short truncated extensionless", "short", shortTruncated, unsupported},
	} {
		if got := SniffPreview(tc.name, tc.sample); got != tc.want {
			t.Errorf("%s: SniffPreview(%q) = %+v, want %+v", tc.label, tc.name, got, tc.want)
		}
	}
}
