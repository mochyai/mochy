// Package sealbox encrypts relayed HTTP request headers with AES-256-GCM,
// binding each ciphertext to its associated data (typically a call ID).
package sealbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// KeySize is the required key length in bytes (AES-256).
const KeySize = 32

var (
	ErrKeySize = errors.New("sealbox: key must be 32 bytes")
	ErrOpen    = errors.New("sealbox: cannot open sealed headers")
)

// Box seals and opens HTTP header maps. It is safe for concurrent use.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d", ErrKeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("sealbox: cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("sealbox: gcm: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal returns nonce||ciphertext of the JSON-encoded headers bound to aad.
func (b *Box) Seal(aad string, h http.Header) ([]byte, error) {
	plain, err := json.Marshal(h)
	if err != nil {
		return nil, fmt.Errorf("sealbox: encode headers: %w", err)
	}
	ns := b.aead.NonceSize()
	out := make([]byte, ns, ns+len(plain)+b.aead.Overhead())
	if _, err := rand.Read(out); err != nil {
		return nil, fmt.Errorf("sealbox: nonce: %w", err)
	}
	return b.aead.Seal(out, out, plain, []byte(aad)), nil
}

// Open authenticates and decrypts sealed headers for aad.
func (b *Box) Open(aad string, s []byte) (http.Header, error) {
	ns := b.aead.NonceSize()
	if len(s) < ns+b.aead.Overhead() {
		return nil, fmt.Errorf("%w: too short", ErrOpen)
	}
	plain, err := b.aead.Open(nil, s[:ns], s[ns:], []byte(aad))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOpen, err)
	}
	var h http.Header
	if err := json.Unmarshal(plain, &h); err != nil {
		return nil, fmt.Errorf("%w: decode: %w", ErrOpen, err)
	}
	return h, nil
}
