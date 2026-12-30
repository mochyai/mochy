package domain

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// ChannelRef names one candidate of a chain: its channel and upstream
// model, and the client key and name the old frontend knows it by.
type ChannelRef struct {
	ID       ChannelID
	Upstream string
	Key      string
	Name     string
}

func (c Candidate) Ref() ChannelRef {
	return ChannelRef{ID: c.Channel, Upstream: c.Upstream, Key: c.Key, Name: c.Name}
}

// HealthKey identifies a candidate among an owner's channels in health and
// in a chain's spent set: the channel and the upstream model, so one
// upstream model failing leaves the channel's others alone.
func (c Candidate) HealthKey() string { return c.Ref().HealthKey() }

func (r ChannelRef) HealthKey() string { return string(r.ID) + "|" + r.Upstream }

// RouteState is the channel chain a branch's calls of one catalog model go
// through, recorded per (owner, branch): the channel the last call used and
// the channels spent since a call was last served. It survives the run, so
// a run that continues by hand, or one taken over after a crash, picks up
// where the last left off.
// LayerState is the persisted chain state of a single routing layer, shared
// between the outer public route (RouteState) and an aggregate's InnerRoute.
type LayerState struct {
	Channel  ChannelRef
	Failed   []string
	ServedAt time.Time
	WarmAt   time.Time
	Calls    int
}

type InnerRoute struct {
	Model string
	LayerState
}

// RouteStop records how a run stopped on its channels so that after salvaged
// tools finish (including across a park or crash takeover), the run still ends
// with the original channel stop and error copy.
type RouteStop struct {
	Kind        StopKind     `json:"kind"`
	Channel     ChannelRef   `json:"channel"`
	At          time.Time    `json:"at"`
	Class       FailureClass `json:"class,omitempty"`
	FailureKind string       `json:"failure_kind,omitempty"`
	Status      int          `json:"status,omitempty"`
	MidStream   bool         `json:"mid_stream,omitempty"`
	Message     string       `json:"message,omitempty"`
}

type RouteState struct {
	Inner *InnerRoute
	Model ModelID
	// Run is the run that recorded it. Admit, when set, is the admit key
	// of a continue the user started: that run takes the state up as its
	// own (Switched, or a plain continue by hand).
	Run     kernel.RunID
	Admit   string
	Channel ChannelRef
	// Failed is the spent channels' HealthKeys, sorted.
	Failed []string
	// Chosen: the user chose Channel, which gets its full retries.
	Chosen bool
	// Switch and Target are where a continue with a switch starts: past
	// Channel and Failed, or on Target, a client key.
	Switch bool
	Target string
	// ServedAt is when a non-primary channel last started serving a
	// successful call on this branch; zero when the primary channel served
	// or the last run failed without serving.
	ServedAt time.Time
	// WarmAt is when Channel last started serving a successful call on this
	// branch at any position (primary or non-primary). StartChain and
	// RoutePreview ignore it; call uses it to decide cross-run cache warmth.
	WarmAt time.Time
	// Calls is the consecutive salvage failure count on the current channel
	// within Run, persisted only on salvage Retry and cleared on success.
	Calls int
	// Stopped records a pending channel stop (StopAllChannels / StopChannelFailed)
	// deferred until salvaged tools from the stopped round finish executing.
	Stopped *RouteStop
}

// SetLayer copies a single-layer persisted snapshot into s.
func (s *RouteState) SetLayer(l LayerState) {
	s.Channel = l.Channel
	s.Failed = l.Failed
	s.ServedAt = l.ServedAt
	s.WarmAt = l.WarmAt
	s.Calls = l.Calls
}

// InnerState projects the recorded inner source chain for pub when s applies
// to pub (no outer switch pending and the inner group model matches).
func (s *RouteState) InnerState(pub Candidate) *RouteState {
	if s == nil || s.Switch || pub.Group == nil || !pub.Matches(s.Channel) || s.Inner == nil || s.Inner.Model != pub.Group.Model {
		return nil
	}
	out := &RouteState{
		Model: s.Model,
		Run:   s.Run,
		Admit: s.Admit,
	}
	out.SetLayer(s.Inner.LayerState)
	return out
}

// Switched is where a continue with a switch away from s starts, admitted
// under admit: s's channel joins the spent ones; target, a client key, is
// where to go, "" for the next channel.
func (s RouteState) Switched(admit, target string) *RouteState {
	failed := slices.Clone(s.Failed)
	if s.Channel.ID != "" {
		failed = append(failed, s.Channel.HealthKey())
	}
	slices.Sort(failed)
	return &RouteState{Model: s.Model, Run: s.Run, Admit: admit, Channel: s.Channel, Failed: slices.Compact(failed),
		Switch: true, Target: target}
}

// Caller is who starts a chain: the call's run, the admit key it was
// admitted under, its catalog model, whether its owner switches channels by
// hand, and the current time for evaluating cache stickiness.
type Caller struct {
	Run    kernel.RunID
	Admit  string
	Model  ModelID
	Manual bool
	Now    time.Time
}

// Start is where a call starts: At indexes the candidates; Failed are the
// spent HealthKeys it carries; Gone is the recorded channel when it can
// no longer serve; Sticky reports that a new automatic run stayed on a
// non-primary channel within its cache TTL, with StickyRemaining giving the
// time left before that window expires.
type Start struct {
	At              int
	Failed          map[string]bool
	Chosen          bool
	Gone            *ChannelRef
	Sticky          bool
	StickyRemaining time.Duration
}

// ChannelGoneError: the channel the branch recorded can no longer serve
// and no other candidate is left.
type ChannelGoneError struct{ Channel ChannelRef }

func (e *ChannelGoneError) Error() string {
	return fmt.Sprintf("provider channel %s is no longer available", e.Channel.Key)
}

// NextFrom is the first candidate from the top other than at and not
// spent; -1 when none is left.
func NextFrom(cs []Candidate, at int, failed map[string]bool) int {
	for i, c := range cs {
		if i != at && !failed[c.HealthKey()] {
			return i
		}
	}
	return -1
}

// IndexOf is ref's candidate, -1 when it is none of them.
func IndexOf(cs []Candidate, ref ChannelRef) int {
	return slices.IndexFunc(cs, func(c Candidate) bool { return c.Matches(ref) })
}

// StartChain is where a call of c starts on cs, the candidates from the
// top, given the branch's recorded state s (nil for none). A new automatic
// run stays on a recently served non-primary channel while its cache TTL
// holds (Sticky=true), and otherwise starts silently from the top. Its own
// run (taken over, or the continue the state was recorded for) starts on the
// recorded channel and carries the spent ones; a manual run stays on the
// recorded channel. A switch starts past the spent channels or on its
// target, which the user chose. A recorded channel that can no longer serve
// is Gone, and the call starts from the top; with every channel spent the
// chain starts over.
func StartChain(cs []Candidate, s *RouteState, c Caller) (Start, error) {
	own := s != nil && (s.Run != "" && s.Run == c.Run || s.Admit != "" && s.Admit == c.Admit)
	if s != nil && s.Switch && !own {
		// A switch recorded for another continue is not this call's.
		cp := *s
		cp.Switch, cp.Target = false, ""
		s = &cp
	}
	if s != nil && !s.Switch && (s.Model != c.Model || !own && !c.Manual) {
		// Another model's chain, or a new automatic run. Within the recorded
		// channel's cache TTL, keep serving on it; otherwise silently fall
		// back to the top without reporting Gone.
		if s.Model == c.Model && !own && !c.Manual && len(s.Failed) == 0 && !s.ServedAt.IsZero() {
			if at := IndexOf(cs, s.Channel); at >= 0 {
				if ttl := cs[at].Policy.StickyTTL; ttl > 0 && !c.Now.Before(s.ServedAt) && c.Now.Sub(s.ServedAt) < ttl {
					return Start{At: at, Failed: map[string]bool{}, Sticky: true, StickyRemaining: ttl - c.Now.Sub(s.ServedAt)}, nil
				}
			}
		}
		s = nil
	}
	st := Start{At: -1, Failed: map[string]bool{}}
	if s == nil {
		if len(cs) == 0 {
			return Start{}, ErrNoReadyCandidate
		}
		return Start{Failed: st.Failed}, nil
	}
	for _, k := range s.Failed {
		st.Failed[k] = true
	}
	at := IndexOf(cs, s.Channel)
	if s.Channel.ID != "" && at < 0 {
		g := s.Channel
		st.Gone = &g
	}
	if len(cs) == 0 {
		if st.Gone != nil {
			return Start{}, &ChannelGoneError{Channel: *st.Gone}
		}
		return Start{}, ErrNoReadyCandidate
	}
	if s.Switch {
		return st.switched(cs, s, at)
	}
	if at < 0 || st.Failed[cs[at].HealthKey()] {
		st.At = NextFrom(cs, -1, st.Failed)
	} else {
		st.At, st.Chosen = at, s.Chosen && own
	}
	if st.At < 0 {
		clear(st.Failed)
		st.At = 0
	}
	return st, nil
}

// switched places a switch: on its target's first channel, which the user
// chose even if it is spent, else past at and the spent ones.
func (st Start) switched(cs []Candidate, s *RouteState, at int) (Start, error) {
	if s.Target != "" {
		st.At = slices.IndexFunc(cs, func(c Candidate) bool { return c.Key == s.Target })
		if st.At < 0 {
			return Start{}, ErrUnknownChannel
		}
		delete(st.Failed, cs[st.At].HealthKey())
		st.Chosen = true
		return st, nil
	}
	if st.At = NextFrom(cs, at, st.Failed); st.At < 0 {
		return Start{}, ErrNoOtherChannel
	}
	return st, nil
}

// SortedKeys is a spent set in its recorded form.
func SortedKeys(failed map[string]bool) []string {
	return slices.Sorted(maps.Keys(failed))
}

// Matches recognizes persisted direct-channel references after conversion to an aggregate.
func (c Candidate) Matches(ref ChannelRef) bool {
	return c.Channel == ref.ID && (c.Upstream == ref.Upstream || c.Group != nil)
}
