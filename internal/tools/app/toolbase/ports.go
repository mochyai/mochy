// Package toolbase holds the genuinely shared ports, tool builders, outcome
// helpers, and image-probing primitives shared across tools/app subpackages.
package toolbase

import (
	"context"
	"errors"
	"io"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelcontrol "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// SettledRunner is implemented by tool wrappers (file, env, web) whose Run
// returns a settled toolrt.Outcome directly without Catalog.run applying an
// extra post-Run context.Cause check that could drop FileState or
// NotConfirmedError outcomes.
type SettledRunner interface {
	RunSettled(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error)
}

// ErrYield is the cause that ends a Resumable attempt's wait when the call
// moves to the background while the underlying process keeps running.
var ErrYield = errors.New("tools: yield to background")

// ErrNoImageStore: without File Space an image has nowhere to be stored,
// and history never holds raw bytes.
var ErrNoImageStore = errors.New("images cannot be read here: File Space is unavailable")

// Worlds reopens a world by Ref; its signature is execenv.Provisioner.Open
// verbatim. ErrNotFound is final, ErrUnavailable retryable.
type Worlds interface {
	Open(ctx context.Context, ref execenv.Ref) (execenv.World, error)
}

// CreatedWorld is a call's world that knows whether its first operation
// made it (environment's CallWorld).
type CreatedWorld interface {
	Created() *envapp.Created
}

// ImageStore holds the owner's images by blob key.
type ImageStore interface {
	PutImage(ctx context.Context, owner kernel.OwnerID, mime string, r io.Reader) (string, error)
	ReadBounded(ctx context.Context, owner kernel.OwnerID, key string, limit int64) ([]byte, string, error)
	Stat(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, error)
	Open(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error)
}

// CloudSpace is the owner's file space for space:/ references without an
// execution environment. Nil when cloud space is disabled.
type CloudSpace interface {
	MoveEntryWithOptions(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, opts filesapp.MoveOptions, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	MoveTree(ctx context.Context, owner kernel.OwnerID, srcDir, dstDir filesdomain.Path, check func(context.Context, store.Tx) error) (int, error)
	SpaceID(ctx context.Context, owner kernel.OwnerID) (string, error)
	Walk(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, fn func(filesdomain.EntryView) error) error
	Read(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, offset, length int64) (filesdomain.EntryView, io.ReadCloser, error)
	Stat(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error)
	URL(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path) (filesapp.Signed, filesdomain.EntryView, error)
	Put(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, data []byte, mediaType string,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	PutExpected(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, data []byte, mediaType string, expected filesdomain.EntryToken,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	CopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst filesdomain.Path,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	DeleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, expected filesdomain.EntryToken, force bool, impactToken string,
		check func(context.Context, store.Tx) error) error
	DeleteTreeWithImpact(ctx context.Context, owner kernel.OwnerID, dir filesdomain.Path, force bool, impactToken string,
		check func(context.Context, store.Tx) error) (int, error)
}

// ConversationImages resolves attachment:/<node_id>/<n> references on the
// caller's branch path.
type ConversationImages interface {
	ResolveAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (wire.Image, error)
	ResolveStoredAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (convapp.StoredAttachment, error)
}

// ModelCatalog lists the models an owner can use, shared by web search and
// image generation tools.
type ModelCatalog interface {
	List(ctx context.Context, owner kernel.OwnerID) ([]modelcontrol.ModelEntry, error)
}

// HasWorld reports whether w is present and advertises at least one capability
// (FS or Process).
func HasWorld(w execenv.World) bool {
	if w == nil {
		return false
	}
	k := w.Capabilities()
	return k.FS || k.Process
}

// StartsInBackground reports whether name honours run_in_background: such a
// call moves to the background as soon as it starts.
func StartsInBackground(name tool.ToolName) bool {
	return name == domain.ToolCopy
}

// ReadBounded reads r whole, failing with tooLarge past limit bytes rather
// than holding more of it.
func ReadBounded(r io.Reader, limit int64, tooLarge error) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, tooLarge
	}
	return b, nil
}

var (
	_ Worlds             = execenv.Provisioner(nil)
	_ ImageStore         = (*filesapp.Keys)(nil)
	_ CloudSpace         = (*filesapp.Space)(nil)
	_ ConversationImages = (*convapp.Service)(nil)
)
