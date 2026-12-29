package domain

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

type ItemKind string

const (
	Turn       ItemKind = "turn"
	TaskNotice ItemKind = "task_notice"
)

// Mode is when a Turn reaches the model: NextCall (the default) and
// SendNow at the next round boundary of the current run, Queued (deliver
// run_end) as a new run after it. SendNow is a NextCall the client asked to
// take over the conversation with: only it supersedes a pending question.
type Mode string

const (
	Queued   Mode = "queued"
	NextCall Mode = "next_call"
	SendNow  Mode = "send_now"
)

type ItemState string

const (
	StatePending   ItemState = "pending"
	StateClaimed   ItemState = "claimed"
	StateWithdrawn ItemState = "withdrawn"
)

// PeerSource identifies the run that sent an ordinary cross-session input.
type PeerSource struct {
	Session kernel.BranchID `json:"from_session_id"`
	Run     kernel.RunID    `json:"from_run_id"`
}

// PartKind identifies whether an entry in Content.PartOrder refers to an
// image in Content.Files or a non-image file in Content.Attachments.
type PartKind string

const (
	PartImage PartKind = "image"
	PartFile  PartKind = "file"
)

// Attachment is a non-image file part carried by a Turn: its stored blob key,
// optional logical file ID, display name, MIME type, and byte size. Stored
// separately from Files so older readers that treat every Files entry as an
// image stay compatible on rollback.
type Attachment struct {
	Key      string `json:"key"`
	FileID   string `json:"file_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Mime     string `json:"mime,omitempty"`
	Size     int64  `json:"size,omitzero"`
	Internal bool   `json:"internal,omitempty"`
}

// ImageMeta carries optional metadata aligned with Content.Files[i]: logical
// FileID (when referencing an existing File Space image) and byte Size. Absent
// when empty so older readers continue reading Content.Files unchanged.
type ImageMeta struct {
	FileID string `json:"file_id,omitempty"`
	Size   int64  `json:"size,omitzero"`
}

// Content holds text, images, and file attachments: Files are stored images
// "<mime>;<key>", and an image whose store failed is its bytes inline
// (InlineImage). Attachments holds non-image stored files. PartOrder, when
// set on mixed turns carrying both images and files, records their exact
// interleaved order so older readers ignore it on rollback while current
// readers preserve the submitted order. A TaskNotice carries the outcome of
// its execution as Text and which task ended how as Notice. Model,
// ImageParams, and Isolated carry frozen turn metadata when a queued turn
// targets an isolated single-turn model (such as pure image generation).
//
// Quoted lines up with Files: Quoted[i], when set, is the attachment
// Files[i] quotes, the image already in the conversation it names, and is
// nil for an image the user uploaded. It is absent when no image quotes
// one. Files alone still holds every image, so a reader that knows nothing
// of Quoted (the previous server) delivers each one, only as an upload.
type Content struct {
	Peer        *PeerSource         `json:"peer,omitempty"`
	Text        string              `json:"text,omitempty"`
	Files       []string            `json:"files,omitempty"`
	ImageMetas  []ImageMeta         `json:"image_metas,omitempty"`
	Attachments []Attachment        `json:"attachments,omitempty"`
	PartOrder   []PartKind          `json:"part_order,omitempty"`
	Quoted      Quotes              `json:"quoted,omitempty"`
	Notice      Notice              `json:"notice,omitzero"`
	Model       string              `json:"model,omitempty"`
	ImageParams *kernel.ImageParams `json:"image_params,omitempty"`
	Isolated    bool                `json:"isolated,omitempty"`
}

// HasValidPartOrder reports whether PartOrder accounts for every entry in
// Files and Attachments using known PartKind values.
func (c Content) HasValidPartOrder() bool {
	if len(c.PartOrder) == 0 || len(c.PartOrder) != len(c.Files)+len(c.Attachments) {
		return false
	}
	var imgs, files int
	for _, k := range c.PartOrder {
		switch k {
		case PartImage:
			imgs++
		case PartFile:
			files++
		default:
			return false
		}
	}
	return imgs == len(c.Files) && files == len(c.Attachments)
}

// ImageMetaAt returns the optional metadata for Files[i], or zero when absent.
func (c Content) ImageMetaAt(i int) ImageMeta {
	if i < 0 || i >= len(c.ImageMetas) {
		return ImageMeta{}
	}
	return c.ImageMetas[i]
}

// Quotes lines up with a list of images (Content.Quoted): the attachment
// each quotes, nil for an upload; an image past its end is an upload too.
type Quotes []*resourceuri.AttachmentRef

// At is the attachment image i quotes, zero for an upload.
func (q Quotes) At(i int) resourceuri.AttachmentRef {
	if i < 0 || i >= len(q) || q[i] == nil {
		return resourceuri.AttachmentRef{}
	}
	return *q[i]
}

// InlineImage is the Files entry of an image whose store failed: a base64
// data URL, which no stored entry starts like.
func InlineImage(mime, b64 string) string { return "data:" + mime + ";base64," + b64 }

// ParseFile reads a Files entry: a stored image's MIME and key, or an
// inline one's MIME and base64 data; ok is false for neither shape.
func ParseFile(f string) (mime, key, data string, ok bool) {
	if rest, inline := strings.CutPrefix(f, "data:"); inline {
		mime, data, ok = strings.Cut(rest, ";base64,")
		return mime, "", data, ok && data != ""
	}
	mime, key, ok = strings.Cut(f, ";")
	return mime, key, "", ok
}

// Notice names a TaskNotice's task (Source, "background_task:<exec>") and
// its end (Status: completed, failed or cancelled), or a monitor (Source
// "monitor:<id>") and what it reports (Status, as in Monitor). A monitor's
// notice keeps TaskID empty, so a server that predates monitors shows it as
// a generic notice.
type Notice struct {
	Source    string         `json:"source"`
	Status    string         `json:"status"`
	TaskID    string         `json:"task_id,omitempty"`
	Tail      string         `json:"tail,omitempty"`
	OutputRef *OutputRef     `json:"output_ref,omitempty"`
	Monitor   *MonitorNotice `json:"monitor,omitempty"`
}

// OutputRef points at the full output when the notice only carries a preview.
// Path is the execution result reference; the remaining fields preserve the
// old display shape for producers that have them.
type OutputRef struct {
	Path          string `json:"path,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
	OriginalBytes int    `json:"original_bytes,omitzero"`
	SavedBytes    int    `json:"saved_bytes,omitzero"`
	Complete      bool   `json:"complete,omitzero"`
	Preview       string `json:"preview,omitempty"`
	Error         string `json:"error,omitempty"`
}

// IdempotencyKey dedupes within an Owner: a client key for a Turn, the
// ExecID for a TaskNotice (D-inbox-11).
type IdempotencyKey string

// Seq orders claims within a branch; the data layer assigns it.
type Seq int64

// Item is one queued turn or task notice.
type Item struct {
	id        ItemID
	owner     kernel.OwnerID
	branch    kernel.BranchID
	kind      ItemKind
	mode      Mode
	content   Content
	key       IdempotencyKey
	seq       Seq
	state     ItemState
	claimedBy kernel.RunID
	queuedAt  time.Time
	// requestHash is the hash of the client request that queued a Turn;
	// sentHash, when set, is the hash before inline images were stored.
	requestHash []byte
	sentHash    []byte
	// config is the run config the request resolved, opaque to inbox; a
	// wake run starts with the earliest pending Turn's.
	config []byte
}

// ItemSnapshot is the persisted form of an Item.
type ItemSnapshot struct {
	ID          ItemID
	Owner       kernel.OwnerID
	Branch      kernel.BranchID
	Kind        ItemKind
	Mode        Mode
	Content     Content
	Key         IdempotencyKey
	Seq         Seq
	State       ItemState
	ClaimedBy   kernel.RunID
	QueuedAt    time.Time
	RequestHash []byte
	SentHash    []byte
	Config      []byte
}

// NewItem builds a Pending Item with Seq 0, which the data layer assigns.
func NewItem(id ItemID, b kernel.BranchID, o kernel.OwnerID, k ItemKind, m Mode,
	c Content, key IdempotencyKey, now time.Time) (Item, ItemQueued, error) {
	it := Item{id: id, owner: o, branch: b, kind: k, mode: m, content: c, key: key,
		state: StatePending, queuedAt: now.UTC()}
	if err := it.validate(); err != nil {
		return Item{}, ItemQueued{}, err
	}
	return it, it.Queued(), nil
}

// RestoreItem rebuilds an Item, rejecting shapes no command produces.
func RestoreItem(s ItemSnapshot) (Item, error) {
	it := Item{id: s.ID, owner: s.Owner, branch: s.Branch, kind: s.Kind, mode: s.Mode,
		content: s.Content, key: s.Key, seq: s.Seq, state: s.State,
		claimedBy: s.ClaimedBy, queuedAt: s.QueuedAt.UTC(), requestHash: cloneHash(s.RequestHash),
		sentHash: cloneHash(s.SentHash), config: cloneHash(s.Config)}
	if err := it.validate(); err != nil {
		return Item{}, fmt.Errorf("%w: %w", ErrInvalidSnapshot, err)
	}
	switch {
	case s.State == StateClaimed && s.ClaimedBy != "":
	case (s.State == StatePending || s.State == StateWithdrawn) && s.ClaimedBy == "":
	default:
		return Item{}, fmt.Errorf("%w: state %q claimed by %q", ErrInvalidSnapshot, s.State, s.ClaimedBy)
	}
	return it, nil
}

// WithRequest is it carrying the request hash (and optional pre-rewrite
// sent hash) of the request that queues it.
func (it Item) WithRequest(hash, sentHash []byte) Item {
	it.requestHash = cloneHash(hash)
	it.sentHash = cloneHash(sentHash)
	return it
}

// WithConfig is it carrying the run config its request resolved.
func (it Item) WithConfig(config []byte) Item {
	it.config = cloneHash(config)
	return it
}

// cloneHash copies hash; no hash is nil, however the store reads it back.
func cloneHash(hash []byte) []byte {
	if len(hash) == 0 {
		return nil
	}
	return slices.Clone(hash)
}

// SameRequest reports whether a retry carrying any of hashes is the request
// that queued it.
func (it Item) SameRequest(hashes ...[]byte) bool {
	if len(it.requestHash) == 0 && len(it.sentHash) == 0 {
		for _, h := range hashes {
			if len(h) > 0 {
				return false
			}
		}
		return true
	}
	for _, stored := range [2][]byte{it.requestHash, it.sentHash} {
		if len(stored) == 0 {
			continue
		}
		for _, h := range hashes {
			if len(h) > 0 && bytes.Equal(stored, h) {
				return true
			}
		}
	}
	return false
}

func (it Item) validate() error {
	switch {
	case it.owner == "":
		return ErrNoOwner
	case it.id == "" || it.branch == "" || it.key == "":
		return fmt.Errorf("%w: id, branch and key are required", ErrInvalidItem)
	case it.kind != Turn && it.kind != TaskNotice:
		return fmt.Errorf("%w: kind %q", ErrInvalidItem, it.kind)
	case it.mode != Queued && it.mode != NextCall && it.mode != SendNow:
		return fmt.Errorf("%w: mode %q", ErrInvalidItem, it.mode)
	case it.kind == TaskNotice && strings.TrimSpace(it.content.Text) == "":
		return ErrEmptyContent
	case it.kind == TaskNotice && (it.content.Notice.Source == "" || it.content.Notice.Status == ""):
		return fmt.Errorf("%w: task notice needs source and status", ErrInvalidItem)
	case it.kind == TaskNotice && it.content.Notice.Monitor != nil && !it.content.Notice.Monitor.valid():
		return fmt.Errorf("%w: monitor notice needs an id and a known status", ErrInvalidItem)
	}
	return nil
}
