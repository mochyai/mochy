package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Cloud is app.Cloud on the owner's cloud space: the memory root is the
// entries under .agents/memories/, real Markdown files the user sees and
// edits, read and written as the owner.
type Cloud struct {
	Lister  *filesapp.ListSpace
	Reader  *filesapp.ReadEntry
	Writer  *filesapp.WriteEntry
	Deleter *filesapp.DeleteEntry
}

var _ app.Cloud = Cloud{}

func (Cloud) LocalRoot() string { return "" }

func actor(o kernel.OwnerID) filesdomain.Actor { return filesdomain.Actor{Owner: o} }

func entryPath(p string) (filesdomain.Path, error) {
	return filesdomain.ParsePath(domain.CloudRoot + "/" + p)
}

func cloudErr(p string, err error) error {
	switch {
	case errors.Is(err, filesdomain.ErrNotFound):
		return fmt.Errorf("%s: %w", p, fs.ErrNotExist)
	case errors.Is(err, filesdomain.ErrVersionConflict):
		return fmt.Errorf("%s: %w", p, app.ErrConflict)
	}
	return err
}

// List walks the root's directories, returning every file with its token and
// modification time.
func (c Cloud) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	root, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		return nil, err
	}
	out := map[string]domain.ListedFile{}
	pending := []filesdomain.Path{root}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for cursor := ""; ; {
			l, err := c.Lister.Do(ctx, actor(o), dir, cursor, filesapp.MaxListLimit)
			if errors.Is(err, filesdomain.ErrNotFound) {
				break
			}
			if err != nil {
				return nil, err
			}
			for _, e := range l.Entries {
				out[strings.TrimPrefix(e.Path.String(), domain.CloudRoot+"/")] = domain.ListedFile{
					Token:   string(e.Token),
					ModTime: e.Modified,
				}
			}
			pending = append(pending, l.Dirs...)
			if cursor = l.Next; cursor == "" {
				break
			}
		}
	}
	return out, nil
}

func (c Cloud) Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	ep, err := entryPath(p)
	if err != nil {
		return nil, "", err
	}
	v, rc, err := c.Reader.Do(ctx, actor(o), ep, 0, filesapp.WholeFile)
	if err != nil {
		return nil, "", cloudErr(p, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return b, string(v.Token), err
}

func writeRequest(o kernel.OwnerID, p string, data []byte, expected string) (filesapp.WriteRequest, error) {
	ep, err := entryPath(p)
	if err != nil {
		return filesapp.WriteRequest{}, err
	}
	media := "application/octet-stream"
	if strings.HasSuffix(p, ".md") {
		media = "text/markdown; charset=utf-8"
	}
	return filesapp.WriteRequest{Actor: actor(o), Path: ep, Data: data, MediaType: media, Expected: filesdomain.EntryToken(expected)}, nil
}

func (c Cloud) PrepareWrite(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) (app.CloudWrite, string, error) {
	req, err := writeRequest(o, p, data, expected)
	if err != nil {
		return nil, "", err
	}
	w, err := c.Writer.Prepare(ctx, req)
	if err != nil {
		return nil, "", cloudErr(p, err)
	}
	return func(ctx context.Context, tx store.Tx) error { return cloudErr(p, w.ApplyIn(ctx, tx)) }, string(w.View().Token), nil
}

func (c Cloud) WriteIf(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Write(ctx, o, p, data, expected)
}

func (c Cloud) Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) error {
	req, err := writeRequest(o, p, data, expected)
	if err != nil {
		return err
	}
	_, err = c.Writer.Do(ctx, req)
	return cloudErr(p, err)
}

func (c Cloud) DeleteIf(ctx context.Context, o kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Delete(ctx, o, p, expected)
}

func (c Cloud) Delete(ctx context.Context, o kernel.OwnerID, p string, expected string) error {
	ep, err := entryPath(p)
	if err != nil {
		return err
	}
	return cloudErr(p, c.Deleter.Do(ctx, actor(o), ep, filesdomain.EntryToken(expected), nil))
}

func (c Cloud) DeleteIn(ctx context.Context, tx store.Tx, o kernel.OwnerID, p string, expected string) error {
	ep, err := entryPath(p)
	if err != nil {
		return err
	}
	return cloudErr(p, c.Deleter.DeleteIn(ctx, tx, actor(o), ep, filesdomain.EntryToken(expected)))
}
