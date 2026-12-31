package domain

import (
	"github.com/mochyai/mochy/internal/kernel"
)

// Frame is one body chunk from a daemon connection. Seq is the daemon seq,
// which starts at 1 for every call.
type Frame struct {
	From   kernel.MachineID
	Epoch  Epoch
	CallID CallID
	Seq    kernel.Seq
	Data   []byte
	End    *Outcome
}

type VerdictKind uint8

const (
	// VerdictDeliver: hand the frame to the in-process waiter, then Ack.
	VerdictDeliver VerdictKind = iota + 1
	// VerdictAppend: store at LogSeq(Base, f.Seq), then Ack.
	VerdictAppend
	// VerdictDupAck: already stored; Ack again so the daemon drops it.
	VerdictDupAck
	// VerdictDrop: from the wrong machine or a stale epoch; Ack with drop.
	VerdictDrop
	// VerdictIgnoreAck: the call or body has ended; Ack without storing.
	VerdictIgnoreAck
	// VerdictGap: an earlier chunk is missing; do not Ack, the daemon resends.
	VerdictGap
)

type Verdict struct {
	Kind VerdictKind
	// Base is the daemon-seq offset to append under (VerdictAppend only).
	Base kernel.Seq
}

// Classify decides what to do with frame f for call c whose log head is
// head; waiter reports an in-process consumer for a memory-delivered body.
// Every acceptance rule for daemon frames lives here (D-machine-14).
func Classify(c *Call, head kernel.Seq, waiter bool, f Frame) Verdict {
	if f.From != c.machine || !c.dispatched || f.Epoch < c.dispEpoch {
		return Verdict{Kind: VerdictDrop}
	}
	if c.Ended() || c.bodyEnded {
		return Verdict{Kind: VerdictIgnoreAck}
	}
	if c.InMemoryBody() && head == 0 {
		if waiter {
			return Verdict{Kind: VerdictDeliver}
		}
		// The daemon resends from its last Ack, so f.Seq-1 was delivered.
		return Verdict{Kind: VerdictAppend, Base: f.Seq - 1}
	}
	next := DaemonSeq(c.base, head) + 1
	switch {
	case f.Seq < next:
		return Verdict{Kind: VerdictDupAck}
	case f.Seq > next:
		return Verdict{Kind: VerdictGap}
	}
	return Verdict{Kind: VerdictAppend, Base: c.base}
}

// ClassifyBatch evaluates a contiguous batch of frames against call c starting
// at log head, reusing Classify for every frame without mutating c. It stops
// at the first VerdictDrop or VerdictGap (inclusive) and transitions any
// trailing frames after an in-batch End to VerdictIgnoreAck.
func ClassifyBatch(c *Call, head kernel.Seq, frames []Frame) []Verdict {
	verdicts := make([]Verdict, 0, len(frames))
	cur := *c
	curHead := head
	for _, f := range frames {
		v := Classify(&cur, curHead, false, f)
		verdicts = append(verdicts, v)
		switch v.Kind {
		case VerdictDrop, VerdictGap:
			return verdicts
		case VerdictAppend:
			if curHead == 0 && !cur.baseSet {
				cur.base = v.Base
				cur.baseSet = true
			}
			curHead++
			if f.End != nil {
				cur.bodyEnded = true
			}
		}
	}
	return verdicts
}
