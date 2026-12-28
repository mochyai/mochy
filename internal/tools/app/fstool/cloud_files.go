package fstool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

var (
	//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
	errCloudUnavailable = errors.New("File Space is unavailable")
	//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
	errCloudNoSpaceID = errors.New("File Space ID is unavailable")
)

// cloudFile is a resolved path in the owner's cloud space together with its
// witness identity ("space:<space_id>", rel_path) and in-process lock.
type cloudFile struct {
	space   toolbase.CloudSpace
	owner   kernel.OwnerID
	path    filesdomain.Path
	display string
	world   string
	policy  *toolrt.PathPolicy
}

// spaceFilePath validates both a file reference and the current run's access.
// Reference images need no editing witness or persistent space ID.
// SpaceFilePath validates and parses a cloud-space file reference under sc's path policy.
func SpaceFilePath(sc toolrt.Scope, display string, ref resourceuri.Parsed, opKind toolrt.PathOp) (filesdomain.Path, error) {
	return spaceFilePath(sc, display, ref, opKind)
}

func spaceFilePath(sc toolrt.Scope, display string, ref resourceuri.Parsed, opKind toolrt.PathOp) (filesdomain.Path, error) {
	if ref.Dir {
		if opKind == toolrt.PathRead {
			return filesdomain.Path{}, domain.SpaceDirError(display, ref.Path)
		}
		return filesdomain.Path{}, domain.DirError(display)
	}
	p, err := filesdomain.ParsePath(ref.Path)
	if err != nil {
		return filesdomain.Path{}, err
	}
	return p, sc.PathPolicy.Check(toolrt.PathSpaceCloud, opKind, p.String())
}

// openCloudFile checks the space file ref names, resolves the owner's
// persistent space ID, and takes the path's operation lock; the caller calls
// unlock.
func openCloudFile(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed, isRead bool) (cloudFile, func(), error) {
	if space == nil {
		return cloudFile{}, nil, errCloudUnavailable
	}
	opKind := toolrt.PathWrite
	if isRead {
		opKind = toolrt.PathRead
	}
	p, err := spaceFilePath(sc, display, ref, opKind)
	if err != nil {
		return cloudFile{}, nil, err
	}
	spaceID, err := space.SpaceID(ctx, sc.Owner)
	if err != nil {
		return cloudFile{}, nil, err
	}
	if spaceID == "" {
		return cloudFile{}, nil, errCloudNoSpaceID
	}
	world := toolbase.CloudWorldKey(spaceID)
	unlock := lockFile(world, p.String())
	return cloudFile{
		space:   space,
		owner:   sc.Owner,
		path:    p,
		display: resourceuri.FormatSpace(p.String()),
		world:   world,
		policy:  sc.PathPolicy,
	}, unlock, nil
}

func (f cloudFile) state(tok filesdomain.EntryToken) *tool.FileState {
	return &tool.FileState{World: f.world, Path: f.path.String(), Version: string(tok)}
}

func (f cloudFile) validateWrite(ctx context.Context, oldExists bool, oldSize int64, oldData, newData []byte) (string, error) {
	return f.policy.CheckWriteContent(ctx, toolrt.WriteValidation{
		Space:     toolrt.PathSpaceCloud,
		WorldKey:  f.world,
		Target:    f.path.String(),
		OldExists: oldExists,
		OldSize:   oldSize,
		OldData:   oldData,
		NewData:   newData,
	})
}

// witness is the baseline the model can see for the file.
func (f cloudFile) witness(sc toolrt.Scope) (tool.FileState, error) {
	return domain.Witness(sc.Files, f.world, f.path.String())
}

func (f cloudFile) saw(tok filesdomain.EntryToken, text string) {
	recordSeen(f.owner, f.world, f.path.String(), string(tok), text)
}

func (f cloudFile) seenAt(v string) *domain.SeenText {
	return lookupSeen(f.owner, f.world, f.path.String(), v)
}

func (f cloudFile) notExist() error {
	//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
	return fmt.Errorf("File does not exist: %s", f.display)
}

// stat describes the cloud entry; exists is false when absent.
func (f cloudFile) stat(ctx context.Context) (filesdomain.EntryView, bool, error) {
	v, err := f.space.Stat(ctx, f.owner, f.path)
	if errors.Is(err, filesdomain.ErrNotFound) {
		return filesdomain.EntryView{}, false, nil
	}
	return v, err == nil, err
}

// readRaw streams up to MaxFileBytes+1 bytes of the cloud entry together with
// its EntryView; exists is false when absent.
func (f cloudFile) readRaw(ctx context.Context) ([]byte, filesdomain.EntryView, bool, error) {
	v, rc, err := f.space.Read(ctx, f.owner, f.path, 0, filesapp.WholeFile)
	if errors.Is(err, filesdomain.ErrNotFound) {
		return nil, filesdomain.EntryView{}, false, nil
	}
	if err != nil {
		return nil, filesdomain.EntryView{}, false, err
	}
	defer rc.Close()
	if v.Size > domain.MaxFileBytes {
		return nil, v, true, nil
	}
	b, err := io.ReadAll(io.LimitReader(rc, domain.MaxFileBytes+1))
	if err != nil {
		return nil, filesdomain.EntryView{}, false, err
	}
	return b, v, true, nil
}

// cloudPutRefused reports a definite pre-commit refusal from PutExpected where
// the entry was not published, so earlier baselines remain intact.
func cloudPutRefused(err error) bool {
	return errors.Is(err, filesdomain.ErrVersionConflict) || errors.Is(err, toolrt.ErrPathDenied) ||
		errors.Is(err, filesdomain.ErrProtectedPrefix) ||
		errors.Is(err, filesdomain.ErrInvalidPath) ||
		errors.Is(err, filesdomain.ErrInvalidDeclaration) ||
		errors.Is(err, filesdomain.ErrTooLarge) ||
		errors.Is(err, filesdomain.ErrNotFound) ||
		isDeleteConfirmErr(err)
}

// putExpected commits data via strict CAS (expected == "" creates only when
// absent). An ambiguous failure returns a NotConfirmedError with an Invalid
// FileState so every earlier baseline of the file is voided.
func (f cloudFile) putExpected(ctx context.Context, data []byte, expected filesdomain.EntryToken, create bool) (*tool.FileState, error) {
	mt := domain.UploadMediaType(f.path.Base(), data)
	check := f.policy.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: f.path.String()})
	v, err := f.space.PutExpected(ctx, f.owner, f.path, data, mt, expected, check)
	switch {
	case err == nil:
		f.saw(v.Token, domain.NormalizeText(string(data)))
		return f.state(v.Token), nil
	case cloudPutRefused(err):
		return nil, err
	}
	s := f.state("")
	s.Invalid = true
	return s, &domain.NotConfirmedError{Create: create, Path: f.display, Err: err}
}

// beginCloudWriteFence validates the cloud path and runs PathPolicy.BeginWriteFence
// before the first Stat/Read, attaching any returned GateFence onto ctx.
func beginCloudWriteFence(ctx context.Context, sc toolrt.Scope, display string, ref resourceuri.Parsed) (context.Context, error) {
	p, err := spaceFilePath(sc, display, ref, toolrt.PathWrite)
	if err != nil {
		return ctx, err
	}
	ctx, wf, err := sc.PathPolicy.BeginWriteFence(ctx, toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: p.String()})
	if err != nil {
		return ctx, err
	}
	if wf.Valid {
		ep := wf.Epoch
		ctx = filesapp.WithGateFence(ctx, filesapp.GateFence{BoundEpoch: &ep, SlotHolder: wf.SlotHolder})
	}
	return ctx, nil
}

// readCloudSpace opens a cloud-space file and streams it through readOpened.
func readCloudSpace(ctx context.Context, images toolbase.ImageStore, space toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed, offset, limit int) (
	fileOutput, *tool.FileState, error) {
	f, unlock, err := openCloudFile(ctx, space, sc, display, ref, true)
	if err != nil {
		return fileOutput{}, nil, err
	}
	v, rc, err := f.space.Read(ctx, f.owner, f.path, 0, filesapp.WholeFile)
	if errors.Is(err, filesdomain.ErrNotFound) {
		unlock()
		return fileOutput{}, nil, f.notExist()
	}
	if err != nil {
		unlock()
		return fileOutput{}, nil, err
	}
	out, st, deliveredText, err := readOpened(ctx, images, sc, readSource{
		world:   f.world,
		path:    f.path.String(),
		display: f.display,
		version: string(v.Token),
		size:    v.Size,
		body:    rc,
	}, offset, limit)
	unlock()
	if err == nil && deliveredText {
		sc.PathPolicy.NotifyRead(ctx, toolrt.ReadEvent{
			Space:    toolrt.PathSpaceCloud,
			WorldKey: f.world,
			Target:   f.path.String(),
		})
	}
	return out, st, err
}

// writeCloud creates a new cloud file (Expected == "") or replaces an existing
// one guarded strictly by its current EntryToken, preserving CRLF endings.
func writeCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, display string, ref resourceuri.Parsed, content string) (string, *tool.FileState, error) {
	ctx, err := beginCloudWriteFence(ctx, sc, display, ref)
	if err != nil {
		return "", nil, err
	}
	f, unlock, err := openCloudFile(ctx, space, sc, display, ref, false)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	st, exists, err := f.stat(ctx)
	if err != nil {
		return "", nil, err
	}
	if !exists {
		warn, err := f.validateWrite(ctx, false, 0, nil, []byte(content))
		if err != nil {
			return "", nil, err
		}
		s, err := f.putExpected(ctx, []byte(content), "", true)
		if errors.Is(err, filesdomain.ErrVersionConflict) {
			return "", nil, errModified
		}
		if err != nil {
			return "", s, err
		}
		return withNotice("File created successfully at: "+f.display+domain.FileStateCurrent, warn), s, nil
	}
	w, hasBaseline, err := domain.WriteWitness(sc.Files, f.world, f.path.String())
	switch {
	case err != nil:
		return "", nil, err
	case hasBaseline && w.Version != string(st.Token):
		return "", nil, errModified
	case !hasBaseline && st.Size > domain.MaxFileBytes:
		return "", nil, domain.ErrNotRead
	}
	expected := st.Token
	oldSize := st.Size
	data := content
	var cur []byte
	if st.Size <= domain.MaxFileBytes {
		var v filesdomain.EntryView
		cur, v, exists, err = f.readRaw(ctx)
		switch {
		case err != nil:
			return "", nil, err
		case !exists:
			return "", nil, errModified
		case hasBaseline && w.Version != string(v.Token):
			return "", nil, errModified
		case !hasBaseline && (v.Size > domain.MaxFileBytes || int64(len(cur)) > domain.MaxFileBytes || isNonTextWriteTarget(f.path.String(), cur)):
			return "", nil, domain.ErrNotRead
		}
		expected = v.Token
		if v.Size <= domain.MaxFileBytes && int64(len(cur)) <= domain.MaxFileBytes {
			oldSize = int64(len(cur))
			if domain.NormalizeText(string(cur)) == content {
				var state *tool.FileState
				if !hasBaseline {
					f.saw(v.Token, content)
					state = f.state(v.Token)
				}
				return domain.NoChangesText(f.display), state, nil
			}
			data = domain.WithLineEndings(string(cur), content)
		} else {
			oldSize = max(v.Size, int64(len(cur)))
			cur = nil
		}
	}
	warn, err := f.validateWrite(ctx, true, oldSize, cur, []byte(data))
	if err != nil {
		return "", nil, err
	}
	s, err := f.putExpected(ctx, []byte(data), expected, false)
	if errors.Is(err, filesdomain.ErrVersionConflict) {
		return "", nil, errModified
	}
	if err != nil {
		return "", s, err
	}
	return withNotice("The file "+f.display+" has been updated successfully."+domain.FileStateCurrent, warn), s, nil
}

// editCloud applies exact string replacement to a cloud-space file, keeping
// world Edit's semantics: on external change it re-matches against the latest
// content, reports the external diff, and commits with Expected = latest token.
func editCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, a editArgs, ref resourceuri.Parsed) (string, *tool.FileState, error) {
	ctx, err := beginCloudWriteFence(ctx, sc, a.FilePath, ref)
	if err != nil {
		return "", nil, err
	}
	f, unlock, err := openCloudFile(ctx, space, sc, a.FilePath, ref, false)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	st, exists, err := f.stat(ctx)
	switch {
	case err != nil:
		return "", nil, err
	case !exists && a.OldString != "":
		return "", nil, f.notExist()
	case !exists:
		warn, err := f.validateWrite(ctx, false, 0, nil, []byte(a.NewString))
		if err != nil {
			return "", nil, err
		}
		s, err := f.putExpected(ctx, []byte(a.NewString), "", true)
		if errors.Is(err, filesdomain.ErrVersionConflict) {
			return "", nil, errModified
		}
		if err != nil {
			return "", s, err
		}
		return withNotice(editedText(f.display, false, ""), warn), s, nil
	case st.Size > domain.MaxFileBytes:
		return "", nil, domain.EditTooLargeError(st.Size)
	}
	raw, v, exists, err := f.readRaw(ctx)
	switch {
	case err != nil:
		return "", nil, err
	case !exists:
		return "", nil, f.notExist()
	case v.Size > domain.MaxFileBytes:
		return "", nil, domain.EditTooLargeError(v.Size)
	case int64(len(raw)) > domain.MaxFileBytes:
		return "", nil, domain.EditTooLargeError(int64(len(raw)))
	case domain.IsUTF16(raw):
		return "", nil, domain.EditUTF16Error(f.display)
	case domain.IsBinary(raw):
		return "", nil, domain.EditBinaryError(f.display)
	}
	content := domain.NormalizeText(string(raw))
	if a.OldString == "" && strings.TrimSpace(content) != "" {
		return "", nil, domain.ErrFileExists
	}
	w, hasBaseline, err := domain.EditWitness(sc.Files, f.world, f.path.String())
	if err != nil {
		return "", nil, err
	}
	notice := ""
	if hasBaseline && w.Version != string(v.Token) {
		notice = domain.ChangedNotice(f.seenAt(w.Version), content)
	}
	out := a.NewString
	if a.OldString != "" {
		req := domain.EditRequest{Path: f.display, Old: a.OldString, New: a.NewString, All: a.ReplaceAll}
		if out, err = domain.Replace(content, req); err != nil {
			var ee *domain.EditError
			if errors.As(err, &ee) {
				ee.Notice = notice
			}
			return "", nil, err
		}
		if out == content {
			var state *tool.FileState
			if !hasBaseline {
				f.saw(v.Token, content)
				state = f.state(v.Token)
			}
			return withNotice(domain.NoChangesText(f.display), notice), state, nil
		}
		out = domain.WithLineEndings(string(raw), out)
	}
	warn, err := f.validateWrite(ctx, true, v.Size, raw, []byte(out))
	if err != nil {
		return "", nil, err
	}
	s, err := f.putExpected(ctx, []byte(out), v.Token, false)
	if errors.Is(err, filesdomain.ErrVersionConflict) {
		return "", nil, errModified
	}
	if err != nil {
		return "", s, err
	}
	return withNotice(editedText(f.display, a.ReplaceAll, notice), warn), s, nil
}
