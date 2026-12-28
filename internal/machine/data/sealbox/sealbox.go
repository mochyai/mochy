// Package sealbox adapts kernel/sealbox onto machine/app.Sealer.
package sealbox

import (
	"net/http"

	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// KeySize is the required key length in bytes (AES-256).
const KeySize = sealbox.KeySize

var (
	ErrKeySize = sealbox.ErrKeySize
	ErrOpen    = sealbox.ErrOpen
)

// Box seals and opens header sets. It is safe for concurrent use.
type Box struct {
	inner *sealbox.Box
}

var _ app.Sealer = (*Box)(nil)

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	inner, err := sealbox.New(key)
	if err != nil {
		return nil, err
	}
	return &Box{inner: inner}, nil
}

// Seal returns nonce||ciphertext of the JSON-encoded headers.
func (b *Box) Seal(id domain.CallID, h http.Header) (domain.SealedHeaders, error) {
	out, err := b.inner.Seal(string(id), h)
	if err != nil {
		return nil, err
	}
	return domain.SealedHeaders(out), nil
}

// Open authenticates and decrypts s for id.
func (b *Box) Open(id domain.CallID, s domain.SealedHeaders) (http.Header, error) {
	return b.inner.Open(string(id), []byte(s))
}
