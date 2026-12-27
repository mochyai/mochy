// Package domain is the model context's domain: channels, catalog models
// with their ordered channel bindings, the branch route chain and the pure
// routing, failure-classification and retry rules. It imports only stdlib and
// kernel; app reduces every outside input to plain values first.
package domain

import "errors"

var (
	ErrInvalidBaseURL             = errors.New("model: base URL must be an absolute http(s) URL")
	ErrInvalidFormat              = errors.New("model: invalid format")
	ErrUnsupportedFormat          = errors.New("model: unsupported format")
	ErrMachineRequired            = errors.New("model: machine id required exactly for machine location")
	ErrInvalidLocation            = errors.New("model: invalid location")
	ErrSystemLocation             = errors.New("model: system channel must send from server")
	ErrEnvKeyScope                = errors.New("model: env key only allowed on system channels")
	ErrInvalidScope               = errors.New("model: invalid scope")
	ErrInvalidCredential          = errors.New("model: invalid credential reference")
	ErrChannelDeleted             = errors.New("model: channel deleted")
	ErrScopeMismatch              = errors.New("model: scope mismatch")
	ErrDuplicateBinding           = errors.New("model: channel already bound")
	ErrBindingNotFound            = errors.New("model: binding not found")
	ErrBadOrder                   = errors.New("model: order is not a permutation of the bindings")
	ErrInvalidUpstream            = errors.New("model: upstream model name required")
	ErrInvalidCapabilities        = errors.New("model: invalid capabilities")
	ErrInvalidImageParams         = errors.New("model: invalid image params")
	ErrNoCandidate                = errors.New("model: model has no bound channel")
	ErrNoReadyCandidate           = errors.New("model: no ready candidate")
	ErrNoSearchCandidate          = errors.New("model: no channel with built-in search")
	ErrInvalidClientKey           = errors.New("model: client key must be non-empty without control characters")
	ErrNameRequired               = errors.New("model: name required")
	ErrInvalidWindow              = errors.New("model: context window must not be negative")
	ErrInvalidCompactionThreshold = errors.New("model: invalid compaction threshold")
	ErrInvalidFormats             = errors.New("model: formats must be distinct and at least one")
	ErrBindingFormatsNotSubset    = errors.New("model: binding formats must be a subset of channel formats")
	ErrInvalidEndpoints           = errors.New("model: invalid endpoints")
	ErrInvalidRoutingPolicy       = errors.New("model: invalid routing policy")
	ErrInvalidBalanceAdapter      = errors.New("model: invalid balance adapter")
	// ErrUnknownChannel: a switch names a provider with no channel for the
	// call's model; ErrNoOtherChannel: no channel is left to switch to.
	ErrUnknownChannel = errors.New("model: channel does not serve this model")
	ErrNoOtherChannel = errors.New("model: no other channel available")
	// ErrDeployAddress: a deployment channel's key goes only to the address
	// and location the deployment configured.
	ErrDeployAddress = errors.New("model: deployment channel address and location are fixed")
)

// NoReadyError is ErrNoReadyCandidate with the skipped channels and every
// hop in try order.
type NoReadyError struct {
	Skipped []Skipped
	Hops    []Hop
}

func (e *NoReadyError) Error() string { return ErrNoReadyCandidate.Error() }

func (e *NoReadyError) Is(target error) bool { return target == ErrNoReadyCandidate }
