// Package domain holds the machine context's aggregates (Pairing, Machine,
// Call), the connection state derived from the holder key (View), the
// CallBody log rules and the pure services that route calls and classify
// daemon frames. It imports only stdlib and kernel.
package domain

import "errors"

var (
	ErrPairingExpired = errors.New("machine: pairing expired")
	ErrPairingClosed  = errors.New("machine: pairing closed")
	// ErrPairingNotApproved: the daemon confirms before the web user
	// approved; the pairing stays open.
	ErrPairingNotApproved = errors.New("machine: pairing not approved yet")
	// ErrMachineLimit: the owner already has as many machines as allowed.
	ErrMachineLimit          = errors.New("machine: machine limit reached")
	ErrAlreadyPaired         = errors.New("machine: already paired")
	ErrKeyRevoked            = errors.New("machine: key revoked")
	ErrMachineRevoked        = errors.New("machine: machine revoked")
	ErrLocalMachineImmutable = errors.New("machine: local machine immutable")
	ErrNotOwner              = errors.New("machine: not owner")
	ErrTransportMismatch     = errors.New("machine: transport mismatch")
	ErrBadSignature          = errors.New("machine: bad signature")
	ErrProtocolUnsupported   = errors.New("machine: protocol unsupported")
	ErrStaleEpoch            = errors.New("machine: stale epoch")
	ErrWrongMachine          = errors.New("machine: wrong machine")
	ErrMachineOffline        = errors.New("machine: machine offline")
	ErrCapabilityMissing     = errors.New("machine: capability missing")
	ErrCallerInvalid         = errors.New("machine: caller invalid")
	ErrCallerLost            = errors.New("machine: caller lease lost")
	// ErrCallClosed is used inside the domain to judge idempotence only.
	ErrCallClosed   = errors.New("machine: call closed")
	ErrBaseFixed    = errors.New("machine: base fixed")
	ErrBodyGap      = errors.New("machine: body gap")
	ErrBodyEnded    = errors.New("machine: body ended")
	ErrBodyTooLarge = errors.New("machine: body too large")

	// ErrInvalid reports a malformed value (key, code, name, op).
	ErrInvalid = errors.New("machine: invalid value")
)
