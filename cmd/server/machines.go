package main

import (
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/host/wire"
)

// DefaultMachineDownloadURL is the machines.download_url default: the
// project's latest release, whose folder holds the client binaries,
// SHA256SUMS and install scripts (.github/workflows/release.yml).
const DefaultMachineDownloadURL = "https://github.com/mochyai/mochy/releases/latest/download"

// machinesOf is the old machines section as user machines' options; nil
// when it is off. applyOldSections has validated and defaulted it.
func machinesOf(f *deployFile) *wire.Machines {
	if f == nil || !f.Machines.Enabled {
		return nil
	}
	m := f.Machines
	out := &wire.Machines{
		MaxMachinesPerUser: m.MaxMachinesPerUser, MaxMessageBytes: m.MaxMessageBytes,
		PingInterval:       time.Duration(m.PingIntervalSeconds) * time.Second,
		PairingStartsPerIP: m.PairingStartsPerIPMinute, PairingStarts: m.PairingStartsPerMinute,
		PairingLookupsPerUser: m.PairingLookupsPerUserMinute,
		DownloadURL:           strings.TrimRight(m.DownloadURL, "/"),
	}
	if out.DownloadURL == "" {
		out.DownloadURL = DefaultMachineDownloadURL
	}
	if g := m.PendingGraceSeconds; g != nil {
		grace := time.Duration(*g) * time.Second
		out.Grace = &grace
	}
	return out
}
