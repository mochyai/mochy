package wails

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxName bounds a saved file's name in bytes, under the 255 most file
// systems allow, leaving room for a " (n)" suffix.
const maxName = 200

// fallbackName names a file whose given name has nothing usable left.
const fallbackName = "download"

// saveIn writes r into dir as a new file named like name. Only name's last
// element is kept, cleared of control characters and a leading dot, so the
// file stays in dir and visible; a name already taken gets " (1)", " (2)" …
// before its extension, as browsers do. An existing file is never
// overwritten. A failed copy removes the partial file.
func saveIn(dir, name string, r io.Reader) error {
	base, ext := splitName(cleanName(name))
	for n := 0; ; n++ {
		got := base + ext
		if n > 0 {
			got = fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
		f, err := os.OpenFile(filepath.Join(dir, got), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		return write(f, r)
	}
}

func write(f *os.File, r io.Reader) error {
	_, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if rerr := os.Remove(f.Name()); rerr != nil {
			return errors.Join(err, rerr)
		}
	}
	return err
}

// cleanName is name's last path element without control characters,
// separators or leading dots, cut to maxName bytes on a rune boundary.
func cleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError || r == ':' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	for len(name) > maxName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" {
		return fallbackName
	}
	return name
}

// splitName splits off the extension, keeping a name that is all
// extension whole.
func splitName(name string) (base, ext string) {
	ext = filepath.Ext(name)
	if ext == name {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}
