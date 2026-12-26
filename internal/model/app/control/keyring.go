package control

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// KeyringReport counts the sealed refs checked and lists the KeyIDs of the
// ones that do not resolve, each with the number of affected channels.
type KeyringReport struct {
	Checked    int
	Unreadable map[string]int
}

// KeyringCheck verifies at startup that every stored sealed ref resolves
// with the configured keyring. Plaintext is dropped at once; no row changes.
type KeyringCheck struct {
	repo ChannelRepo
	src  CredentialSource
}

func NewKeyringCheck(repo ChannelRepo, src CredentialSource) *KeyringCheck {
	return &KeyringCheck{repo: repo, src: src}
}

// Run returns the report and, when anything is unreadable, an error
// wrapping ErrKeyringMismatch; host.Assemble only reports it, as such a
// channel fails alone at call time (F:model#68).
func (k *KeyringCheck) Run(ctx context.Context) (KeyringReport, error) {
	r := KeyringReport{Unreadable: map[string]int{}}
	for sk, err := range k.repo.SealedKeys(ctx) {
		if err != nil {
			return r, err
		}
		r.Checked++
		if _, err := k.src.Resolve(ctx, sk.Binding, sk.Ref); err != nil {
			if ctx.Err() != nil {
				return r, ctx.Err()
			}
			if !errors.Is(err, ErrCredentialNotFound) && !errors.Is(err, ErrCredentialUndecryptable) &&
				!errors.Is(err, ErrUnsupportedRef) {
				return r, err
			}
			r.Unreadable[sk.Ref.KeyID]++
		}
	}
	if len(r.Unreadable) == 0 {
		return r, nil
	}
	ids := make([]string, 0, len(r.Unreadable))
	for id := range r.Unreadable {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return r, fmt.Errorf("%w: key ids %v", ErrKeyringMismatch, ids)
}
