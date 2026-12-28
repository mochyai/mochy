package control

import (
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// TargetOf maps a channel location to an egress target.
func TargetOf(l domain.Location, owner kernel.OwnerID, caller *kernel.LeaseRef) egress.Target {
	return egress.Target{Location: l.Kind, Owner: owner, Machine: l.Machine, Caller: caller}
}

// SendFrom is the location a target sends from, in domain terms.
func SendFrom(t egress.Target) domain.Location {
	return domain.Location{Kind: t.Location, Machine: t.Machine}
}
