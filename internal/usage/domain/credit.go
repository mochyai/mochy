package domain

import (
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
)

var (
	ErrInvalidDebit    = errors.New("usage: invalid debit")
	ErrInvalidCredit   = errors.New("usage: invalid credit")
	ErrCreditConflict  = errors.New("usage: credit id conflicts with recorded credit")
	ErrBalanceOverflow = errors.New("usage: credit exceeds maximum balance")
)

const (
	MaxCreditIDLen  = 128
	MaxBalanceMicro = 1_000_000_000 * MicroCredits
)

type CreditID string
type CreditSpec struct {
	ID            CreditID
	Owner         kernel.OwnerID
	ChannelID     string
	Grant, Amount int64
	Reason        string
}
