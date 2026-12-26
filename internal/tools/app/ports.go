package app

import (
	"context"
	"io"

	"github.com/cloudwego/eino/schema"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Worlds reopens a world by Ref; its signature is execenv.Provisioner.Open
// verbatim. ErrNotFound is final, ErrUnavailable retryable. Worlds that are
// also an execenv.Deferrer (the registry) keep a stop that cannot reach a
// world now.
type Worlds interface {
	Open(ctx context.Context, ref execenv.Ref) (execenv.World, error)
}

// ExecStreams opens a new attempt generation of a tool exec's stream under
// lease and returns its Emitter. It is idempotent per (exec, gen).
type ExecStreams interface {
	OpenAttempt(ctx context.Context, id kernel.ExecID, lease kernel.LeaseRef) (toolrt.Emitter, error)
}

// ExecStops is execution's stop path as a background call sees it
// (D-r4-2, D-r4-16): Watch derives the call's ctx, run for owner,
// cancelled with the stop cause once exec is stopping; Stopping reads the cause it already has,
// nil when it is not stopping.
type ExecStops interface {
	Watch(ctx context.Context, exec kernel.ExecID, owner kernel.OwnerID) (context.Context, func())
	Stopping(ctx context.Context, exec kernel.ExecID) (stop error, err error)
}

// Sessions are the background tasks of a conversation as write_stdin and
// TaskStop reach them; execution's ToolExecs satisfies it. BeginRead
// marks a read of a session, which its result commits (Outcome.Read);
// StopTask stops a task idempotently and waits a bounded time for its end.
type Sessions interface {
	BeginRead(ctx context.Context, sc execapp.ToolScope, id, reader kernel.ExecID) (execapp.Session, error)
	Running(ctx context.Context, sc execapp.ToolScope, tool string) ([]execapp.Session, error)
	StopTask(ctx context.Context, sc execapp.ToolScope, id kernel.ExecID) (execapp.TaskStopped, error)
}

// Reads say how far the model has read a command exec runs; execution's
// ToolExecs satisfies it. WaitRead first waits out a read in flight;
// ReadOf reports one as busy.
type Reads interface {
	WaitRead(ctx context.Context, exec kernel.ExecID) (execapp.ReadState, error)
	ReadOf(ctx context.Context, exec kernel.ExecID) (execapp.ReadState, bool, error)
}

// Notices looks up a pending completion notice on a branch by idempotency key;
// inbox/app.PendingNotice satisfies it. write_stdin reads it when an empty poll
// lands on a session that just ended so it can return the pending completion
// notice instead of reporting the session gone.
type Notices interface {
	Do(ctx context.Context, p kernel.Principal, branch kernel.BranchID, key inboxdomain.IdempotencyKey) (inboxdomain.Item, bool, error)
}

// ImageStore holds the owner's images by blob key. PutImage stores what Read
// and generate_image produce, only creating, by content: the same bytes give
// the same key; an object nothing commits a reference to is reclaimed by
// files. ReadBounded reads a stored image whole for Read of an attachment,
// refusing one over the caller's limit with files' ErrTooLarge; Stat is a
// stored image's size and media type, for generate_image's reference
// images, which pass on by key. files/app.Keys satisfies it in every form.
type ImageStore interface {
	PutImage(ctx context.Context, owner kernel.OwnerID, mime string, r io.Reader) (string, error)
	ReadBounded(ctx context.Context, owner kernel.OwnerID, key string, limit int64) ([]byte, string, error)
	Stat(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, error)
	Open(ctx context.Context, owner kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error)
}

// CloudSpace is the owner's file space as Read, Write, Edit, Delete, Glob,
// Copy, Move, FileInfo and FileDownloadLink reach it for space:/ references,
// without an execution environment. It is nil when the deployment has cloud
// space disabled.
type CloudSpace interface {
	MoveEntryWithOptions(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, opts filesapp.MoveOptions, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	MoveTree(ctx context.Context, owner kernel.OwnerID, srcDir, dstDir filesdomain.Path, check func(context.Context, store.Tx) error) (int, error)
	SpaceID(ctx context.Context, owner kernel.OwnerID) (string, error)
	Walk(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, fn func(filesdomain.EntryView) error) error
	Read(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, offset, length int64) (filesdomain.EntryView, io.ReadCloser, error)
	Stat(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error)
	URL(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path) (filesapp.Signed, filesdomain.EntryView, error)
	// Put writes data to p unconditionally, running check (when set) in the Tx
	// that publishes the entry.
	Put(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, data []byte, mediaType string,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	// PutExpected runs check, when set, in the Tx that publishes the entry.
	PutExpected(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, data []byte, mediaType string, expected filesdomain.EntryToken,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	CopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst filesdomain.Path,
		check func(context.Context, store.Tx) error) (filesdomain.EntryView, error)
	// DeleteEntryWithImpact removes p only when it still holds expected token
	// and enforces conversation reference-count protection unless force is set.
	DeleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, expected filesdomain.EntryToken, force bool, impactToken string,
		check func(context.Context, store.Tx) error) error
	// DeleteTreeWithImpact removes dir and its descendants atomically,
	// enforcing conversation reference-count protection unless force is set.
	DeleteTreeWithImpact(ctx context.Context, owner kernel.OwnerID, dir filesdomain.Path, force bool, impactToken string,
		check func(context.Context, store.Tx) error) (int, error)
}

// ConversationImages resolves an attachment:/<node_id>/<n> reference to the
// stored image it names on the caller's branch path, enforcing owner and
// ancestor-branch visibility; the image's SourceRef names the root original
// when it is itself a scaled copy. A file attachment is
// conversation/app.ErrAttachmentNotImage. conversation/app.Service
// satisfies it.
type ConversationImages interface {
	ResolveAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (wire.Image, error)
	ResolveStoredAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (convapp.StoredAttachment, error)
}

// ImageModelRunner invokes an image-capable model through model routing.
// model/app.Router satisfies it.
type ImageModelRunner interface {
	RunInternal(ctx context.Context, messages []*schema.Message, r modelapp.InternalRun) ([]*schema.Message, error)
}

// ImageModelSettings reads the owner's global default image model key.
// model/app.Settings satisfies it.
type ImageModelSettings interface {
	DefaultImageModel(ctx context.Context, owner kernel.OwnerID) (string, error)
}

// Compile-time checks that the base functions and ports keep the signatures
// their consumers and providers use.
var (
	_ Worlds             = execenv.Provisioner(nil)
	_ ImageStore         = (*filesapp.Keys)(nil)
	_ CloudSpace         = (*filesapp.Space)(nil)
	_ ConversationImages = (*convapp.Service)(nil)
	_ ImageModelRunner   = (*modelapp.Router)(nil)
	_ ImageModelSettings = (*modelapp.Settings)(nil)
	_ ModelCatalog       = (*modelapp.Catalog)(nil)
	_ toolrt.Exec        = (&Catalog{}).Execute
	_ toolrt.AwaitFunc   = (&Catalog{}).AwaitCall
)
