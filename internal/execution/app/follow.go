package app

import (
	"context"
	"errors"
	"iter"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// FollowItem is one step of Follow. Reset withdraws every shown chunk of
// rounds >= Round; it comes with the GenStart Chunk that caused it, or with
// a nil Chunk when an invalid cursor restarts the replay from zero. Live
// marks a chunk taken from the LiveHub before it was durable.
type FollowItem struct {
	Reset bool
	Round int
	Chunk *domain.Chunk
	Live  bool
	// More: Follow already holds the next item and yields it without waiting
	// for a write. False says nothing about what comes next.
	More bool
	// MoreInBatch: Follow already holds the next item in memory from the same
	// batch (without another store read or wake).
	MoreInBatch bool
}

// Follow streams id's chunks after cursor cur until the Seal, to its owner
// only (ErrNotFound otherwise). It resolves every step with domain.Resume
// against the durable head: a reader whose gen was superseded rereads from
// the new GenStart, which it sees as a reset. At the durable tail it takes
// chunks from the LiveHub when this process writes the stream. While the
// LiveHub holds the reader's cursor and only it has woken the reader, the
// next chunks come from this process's own writer, so the reader takes
// them without a durable read; this process's own batcher flush wakes it
// as a live wake does. The LiveHub watch starts before the first look, so
// a stream this process starts holding after the reader read its
// GenStart still wakes it. Any other durable wake (a Resync
// included) or a cursor the LiveHub no longer holds reads the head again.
// Nothing polls (D-r2-8): a writer that loses its fence ends its attempt,
// which drops the stream from the LiveHub and sends its readers back to
// the durable log.
func (s *Service) Follow(ctx context.Context, p kernel.Principal, id kernel.ExecID, cur kernel.Cursor) iter.Seq2[FollowItem, error] {
	return func(yield func(FollowItem, error) bool) {
		if _, err := s.GetStatus(ctx, p, id); err != nil {
			yield(FollowItem{}, err)
			return
		}
		wake, own, cancel := s.d.Tail.SubscribeStream(ctx, id)
		defer cancel()
		pub, unwatch := s.hub.Watch(id)
		defer unwatch()
		liveOnly := false // only the LiveHub woke the reader since the last head read
		for {
			var cs []domain.Chunk
			live := false
			// tail is the durable tail this step read, 0 when it read none: a
			// chunk before it has a successor the next step reads at once.
			var tail int64
			if liveOnly {
				var held bool
				if cs, held = s.hub.Within(id, cur); held {
					if len(cs) == 0 {
						woke, reread := s.waitFrom(ctx, wake, own, pub)
						if !woke {
							yield(FollowItem{}, ctx.Err())
							return
						}
						liveOnly = !reread
						continue
					}
					live = true
				}
			}
			if !live {
				h, err := s.head(ctx, id)
				if err != nil {
					yield(FollowItem{}, err)
					return
				}
				liveOnly, tail = false, h.Tail
				plan, err := domain.Resume(cur, h)
				if errors.Is(err, domain.ErrInvalidCursor) {
					if !yield(FollowItem{Reset: true}, nil) {
						return
					}
					cur = kernel.Cursor{}
					continue
				}
				if err != nil {
					yield(FollowItem{}, err)
					return
				}
				switch plan.Mode {
				case domain.ResumeDone:
					return
				case domain.ResumeRead:
					if cs, err = s.readRange(ctx, id, plan.FromSeq); err != nil {
						yield(FollowItem{}, err)
						return
					}
				case domain.ResumeWait:
					if cs = s.hub.After(id, cur); len(cs) == 0 {
						woke, reread := s.waitFrom(ctx, wake, own, pub)
						if !woke {
							yield(FollowItem{}, ctx.Err())
							return
						}
						liveOnly = !reread
						continue
					}
					live, liveOnly = true, true
				}
			}
			for i := range cs {
				c := cs[i]
				inBatch := i+1 < len(cs)
				more := inBatch || c.Seq < tail
				if !yield(FollowItem{Reset: c.Kind == domain.ChunkGenStart, Round: c.Round, Chunk: &c, Live: live, More: more, MoreInBatch: inBatch}, nil) {
					return
				}
				cur = kernel.Cursor{Gen: c.Gen, Offset: c.Seq}
				if c.Kind == domain.ChunkSeal {
					return
				}
			}
		}
	}
}

// Head is the stream head of id as its owner's readers see it: the
// durable head advanced by the chunks this process wrote and the batcher
// has not flushed yet, which Follow shows too. A plan made from it names
// the chunks a follow at that moment reaches.
func (s *Service) Head(ctx context.Context, p kernel.Principal, id kernel.ExecID) (domain.StreamHead, error) {
	if _, err := s.GetStatus(ctx, p, id); err != nil {
		return domain.StreamHead{}, err
	}
	h, err := s.head(ctx, id)
	if err != nil {
		return h, err
	}
	return h.Advance(s.hub.After(id, kernel.Cursor{Gen: h.Gen, Offset: h.Tail})), nil
}

// head is the head planning reads: Follow may resolve an old cursor to the
// round it is in, so it needs the run's Round marks, not just the latest.
func (s *Service) head(ctx context.Context, id kernel.ExecID) (h domain.StreamHead, err error) {
	err = s.do(ctx, func(u Unit) error {
		h, err = u.Stream().PlanHead(ctx, id)
		return err
	})
	return h, err
}

func (s *Service) readRange(ctx context.Context, id kernel.ExecID, from int64) (cs []domain.Chunk, err error) {
	err = s.do(ctx, func(u Unit) error {
		cs, err = u.Stream().ReadRange(ctx, id, from, s.d.ReadBatch)
		return err
	})
	return cs, err
}

// waitFrom blocks until a wake; woke is false when ctx is done. reread is
// true only for a durable wake: an own flush or a live wake only says the
// LiveHub may hold new chunks, and the loop checks whether it holds the
// cursor before reading the head. A nil channel never fires.
func (s *Service) waitFrom(ctx context.Context, durable, own, live <-chan struct{}) (woke, reread bool) {
	select {
	case <-ctx.Done():
		return false, false
	case <-durable:
		return true, true
	case <-own:
	case <-live:
	}
	return true, false
}
