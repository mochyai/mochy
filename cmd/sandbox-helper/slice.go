package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
)

func runSlice(args []string, stdout io.Writer) error {
	if len(args) != 3 {
		return errors.New("usage: sandbox-helper slice <path> <offset> <length>")
	}
	target := args[0]
	offset, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || offset < 0 {
		return fmt.Errorf("invalid offset %q", args[1])
	}
	length, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil || length < 0 || length > sandboxhelper.MaxSliceBytes {
		return fmt.Errorf("invalid length %q", args[2])
	}
	f, err := openNoFollow(target)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", target)
	}
	size := info.Size()
	var data []byte
	if length > 0 && offset < size {
		want := min(length, size-offset)
		if offset > 0 {
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				return err
			}
		}
		buf := make([]byte, want)
		n, err := io.ReadFull(f, buf)
		if err != nil {
			return fmt.Errorf("file changed while reading %s: %w", target, err)
		}
		if int64(n) != want {
			return fmt.Errorf("file changed while reading %s: short read %d != %d", target, n, want)
		}
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if after.Size() != size || !after.ModTime().Equal(info.ModTime()) {
			return fmt.Errorf("file changed while reading %s", target)
		}
		data = buf[:n]
	}
	line, err := json.Marshal(sandboxhelper.SliceHeader{
		Size:     size,
		ModNanos: info.ModTime().UnixNano(),
		Length:   int64(len(data)),
	})
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := stdout.Write(line); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := stdout.Write(data); err != nil {
			return err
		}
	}
	return nil
}
