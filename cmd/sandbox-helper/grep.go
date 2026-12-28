package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

func runGrep(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	var req sandboxhelper.GrepRequest
	if err := json.NewDecoder(stdin).Decode(&req); err != nil {
		return writeGrepErr(stdout, fmt.Errorf("decode grep request: %w", err))
	}
	if req.Pattern == "" {
		return writeGrepErr(stdout, errors.New("pattern is required"))
	}
	if req.Dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return writeGrepErr(stdout, fmt.Errorf("working dir: %w", err))
		}
		req.Dir = wd
	}
	if req.Root == "" {
		req.Root = req.Dir
	} else if !filepath.IsAbs(req.Root) {
		req.Root = filepath.Join(req.Dir, req.Root)
	}
	if req.Display == "" {
		req.Display = "."
	}
	if req.Mode == "" {
		req.Mode = fsearch.ModeFiles
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = sandboxhelper.MaxGrepOutput
	}
	res, err := fsearch.Grep(ctx, req.Query, maxBytes)
	if err != nil {
		return writeGrepErr(stdout, err)
	}
	return json.NewEncoder(stdout).Encode(sandboxhelper.GrepResponse{
		Output:    res.Output,
		Truncated: res.Truncated,
	})
}

func writeGrepErr(stdout io.Writer, err error) error {
	_ = json.NewEncoder(stdout).Encode(sandboxhelper.GrepResponse{Error: err.Error()}) // best-effort structured error before non-zero exit
	return err
}
