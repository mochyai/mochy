package domain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
)

type (
	// CallID is chosen by the caller, so a retried operation dedupes on both
	// the server and the daemon (D-machine-app-20).
	CallID string
	// InstallID names one desktop installation.
	InstallID string
	// PairingID is high-entropy and known only to the daemon.
	PairingID string
)

// PublicKey is the daemon's ed25519 public key.
type PublicKey []byte

// Valid reports whether k has the ed25519 public key size.
func (k PublicKey) Valid() bool { return len(k) == ed25519.PublicKeySize }

// Fingerprint is SHA-256(PublicKey) as OpenSSH shows a key's:
// "SHA256:" and the unpadded base64 digest. The daemon prints the same
// string, so the user can compare the two.
type Fingerprint string

// FingerprintOf derives the fingerprint shown to the user for comparison.
func FingerprintOf(k PublicKey) Fingerprint {
	sum := sha256.Sum256(k)
	return Fingerprint("SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]))
}

// machineIDOf derives a paired machine's ID from its key. A revoked key can
// never pair again (D-machine-11), so the ID is never reused.
func machineIDOf(k PublicKey) kernel.MachineID {
	sum := sha256.Sum256(k)
	return kernel.MachineID("m" + hex.EncodeToString(sum[:12]))
}

// LocalMachineID derives the deterministic machine ID for a desktop's own host
// so RegisterLocalMachine is an idempotent upsert.
func LocalMachineID(o kernel.OwnerID, i InstallID) kernel.MachineID {
	sum := sha256.Sum256([]byte("local\x00" + string(o) + "\x00" + string(i)))
	return kernel.MachineID("l" + hex.EncodeToString(sum[:12]))
}

// Origin tells a paired daemon from the desktop's own host.
type Origin uint8

const (
	OriginPaired Origin = iota + 1
	OriginLocal
)

// Transport is given by the entry point, never self-reported by the peer.
type Transport uint8

const (
	TransportInproc Transport = iota + 1
	TransportWS
)

// Epoch is the holder generation: the gen of store.Lease("machine/<id>").
type Epoch int64

// Metadata is what the daemon reports about itself; it is display only.
// WorkDir and Shell are where and in what its commands run by default.
type Metadata struct {
	DisplayName   string
	Hostname      string
	OS            string
	Arch          string
	DaemonVersion string
	WorkDir       string
	Shell         string
}

// Clean returns m with every field passed through CleanLabel at the
// lengths the daemon may report.
func (m Metadata) Clean() Metadata {
	return Metadata{
		DisplayName: CleanLabel(m.DisplayName, MaxNameLen), Hostname: CleanLabel(m.Hostname, 255),
		OS: CleanLabel(m.OS, 32), Arch: CleanLabel(m.Arch, 32), DaemonVersion: CleanLabel(m.DaemonVersion, 64),
		WorkDir: CleanLabel(m.WorkDir, maxPathLen), Shell: CleanLabel(m.Shell, maxPathLen),
	}
}

// Capabilities is the primitive set a daemon supports, plus its platform.
type Capabilities struct {
	Exec, FS, Process, HTTPRelay, Preview bool
	OS, Arch                              string
}

// Nonce is a one-shot challenge kept in the connection's memory.
type Nonce struct {
	Value     []byte
	ExpiresAt time.Time
}

// SealedHeaders is ciphertext the domain never interprets.
type SealedHeaders []byte

// MaxNameLen bounds a machine name, in runes.
const MaxNameLen = 64

// maxPathLen bounds a path the daemon reports, in runes.
const maxPathLen = 1024

// checkName cleans a name and cuts it at MaxNameLen runes; nothing visible
// left is invalid.
func checkName(name string) (string, error) {
	n := CleanLabel(name, MaxNameLen)
	if n == "" {
		return "", fmt.Errorf("%w: empty name", ErrInvalid)
	}
	return n, nil
}

// CleanLabel strips control, zero-width and bidi override characters and
// cuts the rest at maxRunes, so text a daemon reports cannot hide or
// reorder what the user sees next to it.
func CleanLabel(s string, maxRunes int) string {
	visible := strings.TrimSpace(strings.Map(func(r rune) rune {
		if invisibleRune(r) {
			return -1
		}
		return r
	}, s))
	if utf8.RuneCountInString(visible) <= maxRunes {
		return visible
	}
	return strings.TrimSpace(string([]rune(visible)[:maxRunes]))
}

func invisibleRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0: // C0, DEL, C1
		return true
	case r >= 0x200b && r <= 0x200f: // zero-width space and joiners, LRM, RLM
		return true
	case r >= 0x202a && r <= 0x202e: // bidi embeddings and overrides
		return true
	case r >= 0x2066 && r <= 0x2069: // bidi isolates
		return true
	case r == 0xfeff: // zero-width no-break space, BOM
		return true
	}
	return false
}
