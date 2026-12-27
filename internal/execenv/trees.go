package execenv

import (
	"context"
	"io"
)

// TreeArchiver streams a file or directory tree out of a world as a tar archive.
type TreeArchiver interface {
	// Archive streams t as a tar archive whose entry names are rooted at
	// t's base name: archiving /w/proj yields proj/a.txt. Symbolic and
	// hard links arrive as link entries, which the caller judges.
	Archive(ctx context.Context, t Target) (io.ReadCloser, error)
}

// TreeExtractor creates directory t and unpacks regular files from tar stream
// r into it, with entry names relative to t.
type TreeExtractor interface {
	Extract(ctx context.Context, t Target, r io.Reader) error
}

// BatchReader is an optional FS capability (exposed via FS.Extensions) that
// reads a batch of small regular files in fewer round-trips than per-file Read.
//
// On success, ReadFiles returns a slice out with len(out) == len(ts) where
// out[i] holds the contents of ts[i] in the exact same order.
// Providers may cap a single response size; if an individual file exceeds
// that cap or changes while being read, ReadFiles returns ErrVersionConflict.
type BatchReader interface {
	ReadFiles(ctx context.Context, ts []Target) ([][]byte, error)
}

// FSExtensions holds the optional capabilities of an FS; unsupported fields
// are nil.
type FSExtensions struct {
	Searcher    Searcher
	Renamer     Renamer
	Archiver    TreeArchiver
	Extractor   TreeExtractor
	BatchReader BatchReader
}
