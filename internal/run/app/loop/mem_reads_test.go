package loop_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
)

// chunk is one stream chunk as a follower would read it.
type chunk struct {
	Cursor kernel.Cursor
	Event  runevent.Event
}

// AddInput queues a send-now Turn whose text is id, claimable at a round
// boundary and at run start. The inbox assigns the seq.
func (m *mem) AddInput(id string, _ kernel.Seq) {
	m.t.Helper()
	m.tx(func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		r := m.d.Inbox.Bind(tx, inboxapp.Listed{List: l})
		it, _, err := inboxapp.EnqueueIn(ctx, r, time.Now(), inboxapp.NewItem{Owner: "o1", Branch: m.branch,
			Kind: inboxdomain.Turn, Mode: inboxdomain.SendNow, Content: inboxdomain.Content{Text: id},
			Key: inboxdomain.IdempotencyKey(id)})
		m.mu.Lock()
		m.items[id] = it.ID()
		m.mu.Unlock()
		return err
	})
}

func (m *mem) WithdrawInput(id string) {
	m.t.Helper()
	m.mu.Lock()
	item := m.items[id]
	m.mu.Unlock()
	if err := inboxapp.NewWithdrawItem(m.d.Stores.InboxDeps()).Do(m.t.Context(), kernel.Principal{Owner: "o1"}, item); err != nil {
		m.t.Fatal(err)
	}
}

// Answer persists a settlement, as inbox would.
func (m *mem) Answer(s domain.Settlement) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answers[s.Key] = s
}

// SetResult persists the result of a child execution.
func (m *mem) SetResult(e kernel.ExecID, s domain.Settlement) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results[e] = s
}

// Answers returns the settlements a test set and, for a question the
// inbox holds unsettled, asked.
func (m *mem) Answers(ctx context.Context, run kernel.RunID, calls []domain.CallKey) ([]domain.Settlement, error) {
	var out []domain.Settlement
	for _, k := range calls {
		m.mu.Lock()
		s, ok := m.answers[k]
		m.mu.Unlock()
		if ok {
			out = append(out, s)
			continue
		}
		qs, err := m.d.Stores.Inbox.CallQuestions(ctx, run, []string{domain.CallID(k)})
		if err != nil {
			return nil, err
		}
		if len(qs) == 0 {
			continue
		}
		intent := domain.IntentQuestion
		if qs[0].Kind() == inboxdomain.KindApproval {
			intent = domain.IntentApproval
		}
		out = append(out, domain.Settlement{Key: k, Kind: domain.SettleAsked, Intent: intent})
	}
	return out, nil
}

func (m *mem) ReadResult(ctx context.Context, e kernel.ExecID, kind tool.DeferKind) (domain.Settlement, bool, error) {
	m.mu.Lock()
	s, ok := m.results[e]
	m.mu.Unlock()
	if ok {
		return s, true, nil
	}
	return app.Settlements{Exec: m.d.Exec}.ReadResult(ctx, e, kind)
}

func (m *mem) HasExec(ctx context.Context, e kernel.ExecID) (bool, error) {
	return app.Settlements{Exec: m.d.Exec}.HasExec(ctx, e)
}

// Put stores media as files would: the same idemKey gives the same key.
func (m *mem) Put(_ context.Context, _ kernel.OwnerID, idem, _ string, r io.Reader) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.blobs[idem]; ok {
		return k, nil
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return "", err
	}
	k := "blob-" + idem
	m.blobs[idem] = k
	return k, nil
}

func (m *mem) Stat(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	return filesapp.ObjectMeta{Key: key}, nil
}

func (m *mem) Refs() *filesapp.RefService { return nil }

// Asks counts the inbox questions of call k of run r1.
func (m *mem) Asks(k domain.CallKey) int {
	m.t.Helper()
	qs, err := m.d.Stores.Inbox.CallQuestions(m.t.Context(), "r1", []string{domain.CallID(k)})
	if err != nil {
		m.t.Fatal(err)
	}
	return len(qs)
}

// Cancelled reports whether k's question of run r1 was settled cancelled.
func (m *mem) Cancelled(k domain.CallKey) bool {
	m.t.Helper()
	qs, err := m.d.Stores.Inbox.CallQuestions(m.t.Context(), "r1", []string{domain.CallID(k)})
	if err != nil {
		m.t.Fatal(err)
	}
	if len(qs) != 1 {
		return false
	}
	o, _ := concluded(m.t, m.d, qs[0])
	return o.Kind == inboxdomain.OutcomeAbandoned
}

// Chunks is what a follower reads from rx1's stream now.
func (m *mem) Chunks() []chunk {
	m.mu.Lock()
	gen := m.lease.Gen
	m.mu.Unlock()
	return streamChunks(m.t, m.d, "rx1", gen)
}

// streamChunks is exec's stream as a follower reads it now: the durable
// chunks, then the live chunks of gen past the durable tail, without the
// chunks a later GenStart voided.
func streamChunks(t *testing.T, d fx, exec kernel.ExecID, gen int64) []chunk {
	t.Helper()
	var cs []execdomain.Chunk
	if err := d.DB.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		var err error
		cs, err = d.ExecStore.Bind(tx).Stream().ReadRange(ctx, exec, 1, 100000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var tail int64
	if n := len(cs); n > 0 {
		tail = cs[n-1].Seq
	}
	live := d.Exec.Hub().After(exec, kernel.Cursor{})
	for _, c := range live {
		if c.Seq > tail && c.Gen == gen {
			cs, tail = append(cs, c), c.Seq
		}
	}
	h := execdomain.StreamHead{Next: 1}.Advance(cs)
	var out []chunk
	for _, c := range cs {
		if c.Kind != execdomain.ChunkData || execdomain.Voided(c, h) {
			continue
		}
		var ev runevent.Event
		if err := json.Unmarshal(c.Payload, &ev); err != nil {
			t.Fatalf("chunk %d: %v", c.Seq, err)
		}
		out = append(out, chunk{Cursor: kernel.Cursor{Gen: c.Gen, Offset: c.Seq}, Event: ev})
	}
	return out
}

// rounds lists rx1's round marks on the durable stream as "round:after".
func (m *mem) rounds() []string {
	m.t.Helper()
	var cs []execdomain.Chunk
	m.tx(func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
		var err error
		cs, err = m.d.ExecStore.Bind(tx).Stream().ReadRange(ctx, "rx1", 1, 100000)
		return err
	})
	var out []string
	for _, c := range cs {
		if c.Kind == execdomain.ChunkRound {
			out = append(out, string(rune('0'+c.Round))+":"+string(c.After))
		}
	}
	return out
}
