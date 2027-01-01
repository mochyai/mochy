package app

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
)

// ErrBadPayload is a tools.await payload that cannot be decoded. It is not
// retryable: the same bytes never decode.
var ErrBadPayload = errors.New("tools: bad await payload")

var errNoExec = fmt.Errorf("%w: no exec", ErrBadPayload)

// payloadVersion guards the persisted encoding; another version is
// ErrBadPayload.
const payloadVersion = 1

// payloadWire is the persisted form of AwaitPayload. It is versioned
// and tagged here so the stored bytes do not depend on toolrt field names;
// the Deferred keeps the tool package's own JSON form.
type payloadWire struct {
	V           int             `json:"v"`
	Owner       kernel.OwnerID  `json:"owner"`
	Tree        kernel.TreeID   `json:"tree,omitempty"`
	Run         kernel.RunID    `json:"run"`
	RunExec     kernel.ExecID   `json:"run_exec,omitempty"`
	Exec        kernel.ExecID   `json:"exec"`
	Deferred    json.RawMessage `json:"deferred"`
	TraceParent string          `json:"traceparent,omitempty"`
}

// KindAwait is the work kind that continues one background tool call.
const KindAwait = "tools.await"

// EncodeAwait encodes the payload of the tools.await item that continues
// one background call. The call must name its exec, which keys the fence.
func EncodeAwait(p AwaitPayload) ([]byte, error) {
	if p.Scope.Exec == "" {
		return nil, errNoExec
	}
	d, err := json.Marshal(p.Deferred)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	return json.Marshal(payloadWire{
		V: payloadVersion, Owner: p.Scope.Owner, Tree: p.Tree, Run: p.Scope.Run,
		RunExec: p.Scope.RunExec, Exec: p.Scope.Exec, Deferred: d,
		TraceParent: p.TraceParent,
	})
}

// DecodeAwait decodes a tools.await payload.
func DecodeAwait(b []byte) (AwaitPayload, error) {
	var w payloadWire
	if err := json.Unmarshal(b, &w); err != nil {
		return AwaitPayload{}, fmt.Errorf("%w: %v", ErrBadPayload, err)
	}
	switch {
	case w.V != payloadVersion:
		return AwaitPayload{}, fmt.Errorf("%w: version %d", ErrBadPayload, w.V)
	case w.Exec == "":
		return AwaitPayload{}, errNoExec
	}
	var p AwaitPayload
	if err := json.Unmarshal(w.Deferred, &p.Deferred); err != nil {
		return AwaitPayload{}, fmt.Errorf("%w: deferred: %v", ErrBadPayload, err)
	}
	p.Scope.Owner, p.Scope.Run, p.Scope.RunExec, p.Scope.Exec = w.Owner, w.Run, w.RunExec, w.Exec
	p.Tree = w.Tree
	p.TraceParent = w.TraceParent
	return p, nil
}

// AwaitFenceKey is the FenceKey of a tools.await item: the ExecFenceKey of
// the call's exec, the same key the round committer acquired for the
// foreground call and released when it went to the background. An
// undecodable payload gives "", which work rejects as an invalid key.
func AwaitFenceKey(payload []byte) string {
	p, err := DecodeAwait(payload)
	if err != nil {
		return ""
	}
	return kernel.ExecFenceKey(p.Scope.Exec)
}

// AwaitTraceParent extracts the W3C traceparent carried by a tools.await
// payload, or "" if absent or undecodable.
func AwaitTraceParent(payload []byte) string {
	p, err := DecodeAwait(payload)
	if err != nil {
		return ""
	}
	return p.TraceParent
}
