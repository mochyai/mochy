package sql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

var _ app.RouteRepo = (*Routes)(nil)

// innerRow is the rollback-compatible stored form of domain.InnerRoute.
// The existing JSON keys ("model", "Channel", "Failed", "calls") stay
// byte-compatible with earlier releases, while optional UnixMilli timestamps
// ("served_at", "warm_at") are omitted when zero and safely ignored on rollback.
type innerRow struct {
	Model    string            `json:"model"`
	Channel  domain.ChannelRef `json:"Channel"`
	Failed   []string          `json:"Failed"`
	ServedAt int64             `json:"served_at,omitempty"`
	WarmAt   int64             `json:"warm_at,omitempty"`
	Calls    int               `json:"calls,omitempty"`
}

// routeRow is the stored form of a domain.RouteState: one JSON document per
// (owner, branch), read with the route inputs and written whole.
type routeRow struct {
	Inner    *innerRow         `json:"inner,omitempty"`
	Model    string            `json:"model"`
	Run      string            `json:"run,omitempty"`
	Admit    string            `json:"admit,omitempty"`
	Channel  string            `json:"channel,omitempty"`
	Upstream string            `json:"upstream,omitempty"`
	Key      string            `json:"key,omitempty"`
	Name     string            `json:"name,omitempty"`
	Failed   []string          `json:"failed,omitempty"`
	Chosen   bool              `json:"chosen,omitempty"`
	Switch   bool              `json:"switch,omitempty"`
	Target   string            `json:"target,omitempty"`
	ServedAt int64             `json:"served_at,omitempty"`
	WarmAt   int64             `json:"warm_at,omitempty"`
	Calls    int               `json:"calls,omitempty"`
	Stopped  *domain.RouteStop `json:"stopped,omitempty"`
}

func encodeTimeMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func decodeTimeMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func encodeRoute(s domain.RouteState) (string, error) {
	var inner *innerRow
	if s.Inner != nil {
		inner = &innerRow{
			Model:    s.Inner.Model,
			Channel:  s.Inner.Channel,
			Failed:   s.Inner.Failed,
			ServedAt: encodeTimeMilli(s.Inner.ServedAt),
			WarmAt:   encodeTimeMilli(s.Inner.WarmAt),
			Calls:    s.Inner.Calls,
		}
	}
	r := routeRow{Inner: inner, Model: string(s.Model), Run: string(s.Run), Admit: s.Admit, Channel: string(s.Channel.ID),
		Upstream: s.Channel.Upstream, Key: s.Channel.Key, Name: s.Channel.Name, Failed: s.Failed, Chosen: s.Chosen,
		Switch: s.Switch, Target: s.Target, ServedAt: encodeTimeMilli(s.ServedAt), WarmAt: encodeTimeMilli(s.WarmAt),
		Calls: s.Calls, Stopped: s.Stopped}
	b, err := json.Marshal(r)
	return string(b), err
}

func decodeRoute(raw string) (*domain.RouteState, error) {
	var r routeRow
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, fmt.Errorf("model: route state: %w", err)
	}
	var inner *domain.InnerRoute
	if r.Inner != nil {
		inner = &domain.InnerRoute{
			Model: r.Inner.Model,
			LayerState: domain.LayerState{
				Channel:  r.Inner.Channel,
				Failed:   r.Inner.Failed,
				ServedAt: decodeTimeMilli(r.Inner.ServedAt),
				WarmAt:   decodeTimeMilli(r.Inner.WarmAt),
				Calls:    r.Inner.Calls,
			},
		}
	}
	s := &domain.RouteState{Inner: inner, Model: domain.ModelID(r.Model), Run: kernel.RunID(r.Run), Admit: r.Admit,
		Channel: domain.ChannelRef{ID: domain.ChannelID(r.Channel), Upstream: r.Upstream, Key: r.Key, Name: r.Name},
		Failed:  r.Failed, Chosen: r.Chosen, Switch: r.Switch, Target: r.Target,
		ServedAt: decodeTimeMilli(r.ServedAt), WarmAt: decodeTimeMilli(r.WarmAt),
		Calls: r.Calls, Stopped: r.Stopped}
	return s, nil
}

// Route reads the branch's chain with the owner's manual switch in one
// statement.
func (r *Routes) Route(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error) {
	var state *domain.RouteState
	var manual bool
	err := read(ctx, r.db, func(q query.Q) error {
		var err error
		state, manual, err = readRoute(q, owner, branch)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return state, manual, err
}

// RouteIn reads the chain after the caller has claimed the branch's run slot.
func (r *Routes) RouteIn(_ context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error) {
	return readRoute(query.Of(tx), owner, branch)
}

func readRoute(q query.Q, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error) {
	var raw string
	var on int64
	err := q.QueryRow(`SELECT COALESCE((SELECT state FROM model_routes WHERE owner = ? AND branch_id = ?), ''),
			COALESCE((SELECT manual_channel_switch FROM model_settings WHERE owner = ?), 0)`,
		string(owner), string(branch), string(owner)).Scan(&raw, &on)
	if err != nil || raw == "" {
		return nil, on != 0, err
	}
	state, err := decodeRoute(raw)
	return state, on != 0, err
}

// SaveRoute upserts the branch's chain, under store.Fenced(*lease) when a
// lease is given.
func (r *Routes) SaveRoute(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState,
	lease *kernel.LeaseRef) error {
	var opts []store.TxOption
	if lease != nil {
		opts = append(opts, store.Fenced(*lease))
	}
	return write(ctx, r.db, func(tx store.Tx) error {
		return r.SaveRouteIn(ctx, tx, owner, branch, s)
	}, opts...)
}

// SaveRouteIn upserts the branch's chain directly within the caller's Tx.
func (r *Routes) SaveRouteIn(_ context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState) error {
	raw, err := encodeRoute(s)
	if err != nil {
		return err
	}
	_, err = query.Of(tx).Exec(`INSERT INTO model_routes (owner, branch_id, state) VALUES (?, ?, ?)
		ON CONFLICT (owner, branch_id) DO UPDATE SET state = excluded.state`, string(owner), string(branch), raw)
	return err
}

// ForgetBranchesIn deletes the chains of bs within the caller's Tx. Branch
// ids are unique across owners, so the owner is not needed; the
// model_routes_branch index serves the lookup.
func (r *Routes) ForgetBranchesIn(_ context.Context, tx store.Tx, bs []kernel.BranchID) error {
	if len(bs) == 0 {
		return nil
	}
	args := make([]any, len(bs))
	for i, b := range bs {
		args[i] = string(b)
	}
	_, err := query.Of(tx).Exec(`DELETE FROM model_routes WHERE branch_id IN (?`+strings.Repeat(", ?", len(bs)-1)+`)`, args...)
	return err
}

// MarkFailed upserts the channel's row under scope; failed_at moves only
// forward past both any recorded failed_at and any cleared_at watermark, so a
// late write of an earlier failure neither shortens a newer window nor
// resurrects a healed row.
func (r *Routes) MarkFailed(ctx context.Context, scope domain.Scope, key string, at time.Time) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO model_channel_failures (owner, channel, failed_at, cleared_at) VALUES (?, ?, ?, 0)
			ON CONFLICT (owner, channel) DO UPDATE SET failed_at = excluded.failed_at
			WHERE excluded.failed_at > model_channel_failures.failed_at
			  AND excluded.failed_at > model_channel_failures.cleared_at`,
			ownerCol(scope), key, at.UnixMilli())
		return err
	})
}

// MarkServed clears any active failure at or before at under scope and
// advances the row's cleared_at watermark, preventing delayed earlier
// MarkFailed writes from resurrecting a healed channel while leaving failures
// strictly after at intact and never re-inserting rows for deleted channels.
func (r *Routes) MarkServed(ctx context.Context, scope domain.Scope, key string, at time.Time) error {
	ms := at.UnixMilli()
	return write(ctx, r.db, func(tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE model_channel_failures
			SET failed_at = 0,
			    cleared_at = CASE WHEN ? > cleared_at THEN ? ELSE cleared_at END
			WHERE owner = ? AND channel = ? AND failed_at <= ?`,
			ms, ms, ownerCol(scope), key, ms)
		return err
	})
}

// SwitchTopic is the Hint a switch-now for a call in another process
// publishes, with a switchHint as payload.
const SwitchTopic = "model.switch"

// switchHint is the stored form of an app.SwitchHint: ids only, so it fits
// store.MaxHintBytes.
type switchHint struct {
	Owner  string `json:"o"`
	Branch string `json:"b"`
	From   string `json:"f,omitempty"`
	To     string `json:"t,omitempty"`
}

// PublishSwitch publishes s in a Tx of its own, which writes nothing else.
func (r *Routes) PublishSwitch(ctx context.Context, s app.SwitchHint) error {
	b, err := json.Marshal(switchHint{Owner: string(s.Owner), Branch: string(s.Branch), From: string(s.From), To: string(s.To)})
	if err != nil {
		return err
	}
	return write(ctx, r.db, func(tx store.Tx) error { return r.db.Hints().Publish(tx, SwitchTopic, b) })
}

// Switches is every process's switch-nows; a Resync or a payload that does
// not decode carries none.
func (r *Routes) Switches(ctx context.Context) <-chan app.SwitchHint {
	hints := r.db.Hints().Subscribe(ctx, SwitchTopic)
	out := make(chan app.SwitchHint)
	go func() {
		defer close(out)
		for h := range hints {
			var s switchHint
			if h.Topic != SwitchTopic || json.Unmarshal(h.Payload, &s) != nil || s.Branch == "" {
				continue
			}
			select {
			case out <- app.SwitchHint{Owner: kernel.OwnerID(s.Owner), Branch: kernel.BranchID(s.Branch), From: domain.ChannelID(s.From), To: domain.ChannelID(s.To)}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}
