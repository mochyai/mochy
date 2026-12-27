package docker

import (
	"testing"

	"github.com/moby/moby/api/types/system"
)

func TestDaemonBootKeyTracksHostBootIDAndNetworkConfig(t *testing.T) {
	orig := readHostBootID
	t.Cleanup(func() { readHostBootID = orig })

	bootID := "boot-uuid-1"
	readHostBootID = func() string { return bootID }

	info := system.Info{
		KernelVersion:   "6.8.0-generic",
		OperatingSystem: "Ubuntu 24.04",
		DefaultRuntime:  "runc",
	}
	p := &Provider{cfg: Config{
		NetworkMode:  "managed",
		BridgeName:   DefaultBridgeName,
		BridgeSubnet: "172.30.0.0/16",
		BlockedCIDRs: "10.0.0.0/8",
		Runtime:      "runsc",
	}}
	k1 := p.daemonBootKey(info)

	// Host reboot changes boot_id even when KernelVersion/OS/DefaultRuntime match.
	bootID = "boot-uuid-2"
	k2 := p.daemonBootKey(info)
	if k2 == k1 {
		t.Fatalf("daemonBootKey unchanged after host boot_id change: %q", k1)
	}

	// Changing network mode invalidates boot key.
	p2 := &Provider{cfg: p.cfg}
	p2.cfg.NetworkMode = "none"
	if k3 := p2.daemonBootKey(info); k3 == k2 {
		t.Fatalf("daemonBootKey unchanged after NetworkMode change: %q", k2)
	}

	// Changing bridge subnet invalidates boot key.
	p3 := &Provider{cfg: p.cfg}
	p3.cfg.BridgeSubnet = "172.31.0.0/16"
	if k4 := p3.daemonBootKey(info); k4 == k2 {
		t.Fatalf("daemonBootKey unchanged after BridgeSubnet change: %q", k2)
	}
}
