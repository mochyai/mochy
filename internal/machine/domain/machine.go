package domain

import (
	"cmp"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Machine is a user computer bound to one Owner, or the desktop's own host.
type Machine struct {
	id        kernel.MachineID
	owner     kernel.OwnerID
	origin    Origin
	pub       PublicKey
	fp        Fingerprint
	install   InstallID
	name      string
	meta      Metadata
	caps      Capabilities
	proto     ProtocolVersion
	revokedAt time.Time
	createdAt time.Time
	lastSeen  time.Time
	// ended is the last recorded end of a holding of its key; it is written
	// on its own (Tx.EndHolding), never by saving the machine.
	ended HoldingEnd
}

// NewPairedMachine creates the machine from a confirmed pairing.
func NewPairedMachine(ev MachinePaired) *Machine {
	m := &Machine{
		id: ev.MachineID, owner: ev.Owner, origin: OriginPaired,
		pub: append(PublicKey(nil), ev.PublicKey...), fp: ev.Fingerprint,
		name: ev.Name, meta: ev.Meta, createdAt: ev.At,
	}
	return m
}

// NewLocalMachine creates the desktop's own host. Its ID is derived from
// (owner, install), so registering twice yields the same machine.
func NewLocalMachine(owner kernel.OwnerID, install InstallID, meta Metadata) *Machine {
	name := meta.DisplayName
	if name == "" {
		name = meta.Hostname
	}
	if n, err := checkName(name); err == nil {
		name = n
	} else {
		name = "This computer"
	}
	return &Machine{
		id: LocalMachineID(owner, install), owner: owner, origin: OriginLocal,
		install: install, name: name, meta: meta,
	}
}

func (m *Machine) Rename(name string) (MachineRenamed, error) {
	if m.Revoked() {
		return MachineRenamed{}, ErrMachineRevoked
	}
	n, err := checkName(name)
	if err != nil {
		return MachineRenamed{}, err
	}
	m.name = n
	return MachineRenamed{MachineID: m.id, Name: n}, nil
}

// ApplyHello records what a verified hello reports; changed is false when
// nothing differs, so the caller can skip the save. A paired machine also
// takes the daemon's hostname, OS, arch and version (its display name is
// the owner's) and is seen at the hello.
func (m *Machine) ApplyHello(h VerifiedHello) (MachineCapabilitiesChanged, bool) {
	if h.machine != m.id {
		return MachineCapabilitiesChanged{}, false
	}
	changed := m.caps != h.caps || m.proto != h.version
	m.caps, m.proto = h.caps, h.version
	if m.origin == OriginPaired {
		if meta := h.meta.Clean(); meta != (Metadata{}) {
			next := Metadata{
				DisplayName:   m.meta.DisplayName,
				Hostname:      cmp.Or(meta.Hostname, m.meta.Hostname),
				OS:            cmp.Or(meta.OS, m.meta.OS),
				Arch:          cmp.Or(meta.Arch, m.meta.Arch),
				DaemonVersion: cmp.Or(meta.DaemonVersion, m.meta.DaemonVersion),
				WorkDir:       cmp.Or(meta.WorkDir, m.meta.WorkDir),
				Shell:         cmp.Or(meta.Shell, m.meta.Shell),
			}
			changed = changed || m.meta != next
			m.meta = next
		}
		changed = changed || !m.lastSeen.Equal(h.at)
		m.lastSeen = h.at
	}
	if !changed {
		return MachineCapabilitiesChanged{}, false
	}
	return MachineCapabilitiesChanged{MachineID: m.id, Capabilities: m.caps, ProtocolVersion: m.proto}, true
}

// Revoke must run in the same transaction as the fence of its holder key.
// A revoked machine is never held again: Connect saves the machine at the
// version it verified the hello on, so Revoke and Connect cannot both
// commit. Revoking twice returns the first revocation again.
func (m *Machine) Revoke(by kernel.Principal, now time.Time) (MachineRevoked, error) {
	if m.origin == OriginLocal {
		return MachineRevoked{}, ErrLocalMachineImmutable
	}
	if by.Owner != m.owner {
		return MachineRevoked{}, ErrNotOwner
	}
	if !m.Revoked() {
		m.revokedAt = now
	}
	return MachineRevoked{Owner: m.owner, MachineID: m.id, At: m.revokedAt}, nil
}

// CheckOwner reports ErrNotOwner unless o owns m.
func (m *Machine) CheckOwner(o kernel.OwnerID) error {
	if o == "" || o != m.owner {
		return ErrNotOwner
	}
	return nil
}

func (m *Machine) ID() kernel.MachineID             { return m.id }
func (m *Machine) Owner() kernel.OwnerID            { return m.owner }
func (m *Machine) Origin() Origin                   { return m.origin }
func (m *Machine) PublicKey() PublicKey             { return m.pub }
func (m *Machine) Fingerprint() Fingerprint         { return m.fp }
func (m *Machine) InstallID() InstallID             { return m.install }
func (m *Machine) Name() string                     { return m.name }
func (m *Machine) Metadata() Metadata               { return m.meta }
func (m *Machine) Capabilities() Capabilities       { return m.caps }
func (m *Machine) ProtocolVersion() ProtocolVersion { return m.proto }
func (m *Machine) Revoked() bool                    { return !m.revokedAt.IsZero() }
func (m *Machine) RevokedAt() time.Time             { return m.revokedAt }
func (m *Machine) CreatedAt() time.Time             { return m.createdAt }
func (m *Machine) LastSeen() time.Time              { return m.lastSeen }
func (m *Machine) HoldingEnded() HoldingEnd         { return m.ended }
