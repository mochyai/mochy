package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	identitydomain "github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

const avatarBackfillBatchSize = 200

// AvatarBackfiller copies pre-existing cloud-space avatar entries under
// identitydomain.AvatarPrefix into their direct object-store keys
// ("u/<owner>/.profile/...") once on startup, leaving files_entries and
// files_objects intact for rollback safety.
//
// Rolling-deploy trade-off: an older pod writing a new legacy avatar during a
// brief rolling window after completion can be reconciled idempotently by
// deleting the "identity_avatars" row from files_backfill_state and restarting.
type AvatarBackfiller struct {
	tx    txRepos
	blobs Blobs
	clock Clock
	log   *slog.Logger
	batch int
}

// NewAvatarBackfiller constructs a one-time idempotent startup backfiller for
// legacy cloud-space avatars.
func NewAvatarBackfiller(t store.Transactor, bind Binder, blobs Blobs, c Clock, log *slog.Logger) *AvatarBackfiller {
	if log == nil {
		log = slog.Default()
	}
	return &AvatarBackfiller{
		tx:    txRepos{t, bind},
		blobs: blobs,
		clock: c,
		log:   log,
		batch: avatarBackfillBatchSize,
	}
}

type avatarCursor struct {
	Owner kernel.OwnerID `json:"o"`
	Path  string         `json:"p"`
}

func encodeAvatarCursor(owner kernel.OwnerID, p string) (string, error) {
	b, err := json.Marshal(avatarCursor{Owner: owner, Path: p})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeAvatarCursor(cursor string) (kernel.OwnerID, string, error) {
	if cursor == "" {
		return "", "", nil
	}
	var c avatarCursor
	if err := json.Unmarshal([]byte(cursor), &c); err != nil {
		return "", "", fmt.Errorf("files: invalid avatar backfill cursor %q: %w", cursor, err)
	}
	if c.Owner == "" || c.Path == "" {
		return "", "", fmt.Errorf("files: incomplete avatar backfill cursor %q", cursor)
	}
	return c.Owner, c.Path, nil
}

// Run copies any unmigrated legacy ".profile/*" entries to their direct
// blob.Store keys and records monotonic completion state in
// files_backfill_state via atomic CAS. Once completed, subsequent boots
// perform a single PK read and zero blob calls.
func (b *AvatarBackfiller) Run(ctx context.Context) error {
	if b == nil {
		return nil
	}
	if b.tx.t == nil || b.blobs == nil || b.clock == nil {
		return errors.New("files: avatar backfiller requires transactor, blobs and clock")
	}
	var (
		persistedCursor string
		completed       bool
	)
	err := b.tx.read(ctx, func(s Store) (err error) {
		persistedCursor, completed = "", false
		persistedCursor, completed, err = s.BackfillState(domain.BackfillNameIdentityAvatars)
		return err
	})
	if err != nil {
		return fmt.Errorf("files: read avatar backfill state: %w", err)
	}
	if completed {
		return nil
	}

	batchSize := b.batch
	if batchSize <= 0 {
		batchSize = avatarBackfillBatchSize
	}
	afterOwner, afterPath, err := decodeAvatarCursor(persistedCursor)
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var entries []domain.EntryView
		err := b.tx.read(ctx, func(s Store) (err error) {
			entries = nil
			entries, err = s.EntriesByPrefix(identitydomain.AvatarPrefix, afterOwner, afterPath, batchSize)
			return err
		})
		if err != nil {
			return fmt.Errorf("files: scan legacy avatar entries: %w", err)
		}
		for _, e := range entries {
			if err := b.copyOne(ctx, e); err != nil {
				return err
			}
		}

		nextCursor := persistedCursor
		if len(entries) > 0 {
			last := entries[len(entries)-1]
			afterOwner, afterPath = last.Owner, last.Path.String()
			enc, err := encodeAvatarCursor(afterOwner, afterPath)
			if err != nil {
				return fmt.Errorf("files: encode avatar backfill cursor: %w", err)
			}
			nextCursor = enc
		}
		done := len(entries) < batchSize
		var advanced bool
		err = b.tx.do(ctx, func(s Store) (err error) {
			advanced = false
			var comp *time.Time
			if done {
				now := b.clock.Now()
				comp = &now
			}
			advanced, err = s.SaveBackfillStateCAS(domain.BackfillNameIdentityAvatars, persistedCursor, nextCursor, comp)
			return err
		})
		if err != nil {
			return fmt.Errorf("files: save avatar backfill state: %w", err)
		}
		if advanced {
			persistedCursor = nextCursor
			if done {
				return nil
			}
			continue
		}
		// Another runner updated files_backfill_state concurrently: reload and
		// unconditionally adopt its DB-ordered cursor (or exit if completed).
		var (
			reloaded string
			reDone   bool
		)
		err = b.tx.read(ctx, func(s Store) (err error) {
			reloaded, reDone = "", false
			reloaded, reDone, err = s.BackfillState(domain.BackfillNameIdentityAvatars)
			return err
		})
		if err != nil {
			return fmt.Errorf("files: reload avatar backfill state: %w", err)
		}
		if reDone {
			return nil
		}
		ro, rp, err := decodeAvatarCursor(reloaded)
		if err != nil {
			return err
		}
		persistedCursor = reloaded
		afterOwner, afterPath = ro, rp
	}
}

func (b *AvatarBackfiller) copyOne(ctx context.Context, e domain.EntryView) error {
	dstKey, err := identitydomain.AvatarBlobKey(e.Owner, identitydomain.FileKey(e.Path.String()))
	if err == nil {
		err = blob.ValidKey(dstKey)
	}
	if err != nil {
		b.log.WarnContext(ctx, "files: skip legacy avatar with invalid key", "owner", e.Owner, "path", e.Path.String(), "err", err)
		return nil
	}
	if _, err := b.blobs.Stat(ctx, dstKey); err == nil {
		return nil
	} else if !errors.Is(err, blob.ErrNotFound) {
		return fmt.Errorf("files: stat direct avatar %q: %w", dstKey, err)
	}

	srcKey := domain.ObjectKey(e.Owner, e.ObjectID)
	rc, info, err := b.blobs.Get(ctx, srcKey, blob.Whole)
	if errors.Is(err, blob.ErrNotFound) {
		b.log.WarnContext(ctx, "files: skip legacy avatar with missing source blob", "owner", e.Owner, "path", e.Path.String(), "src", srcKey)
		return nil
	}
	if err != nil {
		return fmt.Errorf("files: read legacy avatar %q: %w", srcKey, err)
	}
	limit := identitydomain.DefaultAvatarPolicy.MaxBytes
	data, rerr := io.ReadAll(io.LimitReader(rc, limit+1))
	_ = rc.Close()
	if rerr != nil {
		return fmt.Errorf("files: stream legacy avatar %q: %w", srcKey, rerr)
	}
	if len(data) == 0 || int64(len(data)) > limit {
		b.log.WarnContext(ctx, "files: skip legacy avatar outside size bounds", "owner", e.Owner, "path", e.Path.String(), "bytes", len(data))
		return nil
	}

	ct := e.MediaType
	if ct == "" {
		ct = info.ContentType
	}
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	opts := blob.PutOpts{
		ContentType: ct,
		Size:        int64(len(data)),
		SHA256:      blob.SHA256(sha256.Sum256(data)),
	}
	if _, err := b.blobs.Put(ctx, dstKey, bytes.NewReader(data), opts); err != nil && !errors.Is(err, blob.ErrExists) {
		return fmt.Errorf("files: write direct avatar %q: %w", dstKey, err)
	}
	return nil
}
