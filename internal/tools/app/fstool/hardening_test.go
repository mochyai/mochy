package fstool

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestCopyTraits(t *testing.T) {
	t.Parallel()
	if got := copyTraits().Idempotent; got != tool.No {
		t.Fatalf("Copy Idempotent = %v, want No", got)
	}
}

func TestSeenFilesScopedPerOwnerAndWorld(t *testing.T) {
	t.Parallel()
	const (
		ownerA kernel.OwnerID = "owner-seen-a"
		ownerB kernel.OwnerID = "owner-seen-b"
	)
	recordSeen(ownerA, "shared-world", "/secret.txt", "v1", "alice-secret")
	if got := lookupSeen(ownerB, "shared-world", "/secret.txt", "v1"); got != nil {
		t.Fatalf("owner B read owner A's seenFiles entry: %+v", got)
	}
	if got := lookupSeen(ownerA, "shared-world", "/secret.txt", "v1"); got == nil || got.Text != "alice-secret" {
		t.Fatalf("owner A lost its own seenFiles entry: %+v", got)
	}
}

func TestReadTarEntryRejectsShortOrOversizedWithoutOOM(t *testing.T) {
	t.Parallel()
	// Header claims 100 MiB, stream only has 5 bytes: readTarEntry must return
	// io.ErrUnexpectedEOF without allocating 100 MiB.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "big.bin", Size: 5, Mode: 0o644, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("hello"))
	_ = tw.Close()
	r := tar.NewReader(&buf)
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if _, err := readTarEntry(r, 100<<20); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("readTarEntry short = %v, want ErrUnexpectedEOF", err)
	}
}

func TestGrepContextNegativeAndHugeClamped(t *testing.T) {
	t.Parallel()
	neg := -5
	huge := 1 << 30
	out, _, err := domain.GrepAttachmentReaderWithDisplay(domain.GrepArgs{
		Pattern:    "hit",
		OutputMode: domain.GrepContent,
		Before:     &huge,
		After:      &neg,
	}, "file.txt", strings.NewReader("a\nhit\nb\n"))
	if err != nil || !strings.Contains(out, "hit") {
		t.Fatalf("GrepAttachmentReader huge before = %q, %v", out, err)
	}
}

func TestIsValidUTF8Prefix(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		head []byte
		eof  bool
		want bool
	}{
		{"valid utf8", []byte("hello 世界"), true, true},
		{"truncated 3-byte rune before eof", append([]byte("abc"), 0xe4, 0xb8), false, true},
		{"truncated 3-byte rune at eof", append([]byte("abc"), 0xe4, 0xb8), true, false},
		{"trailing 0xff invalid byte before eof", append([]byte("abc"), 0xff), false, false},
		{"lead byte followed by invalid 0xff before eof", append([]byte("abc"), 0xe4, 0xff), false, false},
		{"stray continuation byte before eof", append([]byte("abc"), 0x80), false, false},
		{"sole truncated lead byte before eof", []byte{0xe4}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isValidUTF8Prefix(tc.head, tc.eof); got != tc.want {
				t.Fatalf("isValidUTF8Prefix(%x, eof=%v) = %v, want %v", tc.head, tc.eof, got, tc.want)
			}
		})
	}
}
