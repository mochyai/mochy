package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"unicode/utf8"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
)

func runLS(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: sandbox-helper ls <dir> <limit>")
	}
	dir := args[0]
	limit, err := strconv.Atoi(args[1])
	if err != nil || limit <= 0 {
		return fmt.Errorf("invalid limit %q", args[1])
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()

	ents, err := f.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	truncated := len(ents) > limit
	if truncated {
		ents = ents[:limit]
	}
	out := make([]sandboxhelper.LSEntry, 0, len(ents))
	for _, d := range ents {
		name := d.Name()
		e := sandboxhelper.LSEntry{
			IsDir:     d.IsDir(),
			IsRegular: d.Type().IsRegular(),
			IsSymlink: d.Type()&fs.ModeSymlink != 0,
		}
		if utf8.ValidString(name) {
			e.Name = name
		} else {
			e.NameB64 = base64.StdEncoding.EncodeToString([]byte(name))
		}
		if info, ierr := d.Info(); ierr == nil {
			e.Size = info.Size()
			e.ModUnix = info.ModTime().Unix()
		}
		out = append(out, e)
	}
	return json.NewEncoder(stdout).Encode(sandboxhelper.LSResponse{
		Entries:   out,
		Truncated: truncated,
	})
}
