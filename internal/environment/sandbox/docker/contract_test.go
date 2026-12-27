package docker_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker"
	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/execenvtest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// TestContract runs execenvtest on real containers: every peer is another
// Provider on the same daemon, as another server process would be.
func TestContract(t *testing.T) {
	base := dockertest.New(t)
	execenvtest.Run(t, func(t *testing.T) execenvtest.Subject {
		gate := &docker.Gate{}
		peer := func() execenv.Provisioner { return docker.Peer(base, gate) }
		owner := kernel.OwnerID("o-" + randHex(6))
		return execenvtest.Subject{
			Driver:   docker.Peer(base, gate).Driver(),
			NewPeer:  peer,
			Crashing: func() execenv.Provisioner { return crashing{docker.Peer(base, gate)} },
			NewWorld: func(label execenv.Label) (execenv.WorldKey, execenv.Spec) {
				return execenv.WorldKey("w-" + randHex(8)), execenv.Spec{Owner: owner, Label: label}
			},
			Stranger:        "stranger",
			RestartWorld:    func(ctx context.Context, ref execenv.Ref) error { return docker.Restart(ctx, base, ref) },
			MakeUnreachable: func(execenv.Ref) { gate.Down() },
			Restore:         func(execenv.Ref) { gate.Up() },
			NotApplicable: contract.NotApplicable{
				"MoveHolder": "every server process reaches the daemon itself; no process holds a container",
				"Revoke":     "a container has no pairing to revoke",
				"HostEnv":    "a container has its image's environment, not the server's",
				"LoginShell": "scripts run in a plain shell -c, as the old container runner ran them",
			},
		}
	})
	t.Run("Renamer", func(t *testing.T) {
		execenvtest.TestRenamer(t, func(t *testing.T) execenvtest.Subject {
			gate := &docker.Gate{}
			peer := func() execenv.Provisioner { return docker.Peer(base, gate) }
			owner := kernel.OwnerID("o-" + randHex(6))
			return execenvtest.Subject{
				Driver:  docker.Peer(base, gate).Driver(),
				NewPeer: peer,
				NewWorld: func(label execenv.Label) (execenv.WorldKey, execenv.Spec) {
					return execenv.WorldKey("w-" + randHex(8)), execenv.Spec{Owner: owner, Label: label}
				},
				Stranger: "stranger",
			}
		})
	})
}

// crashing starts the process and then fails as if the caller died before
// it saw the result.
type crashing struct{ *docker.Provider }

func (c crashing) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	w, err := c.Provider.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	return crashWorld{w}, nil
}

type crashWorld struct{ execenv.World }

func (w crashWorld) Process() execenv.Process { return crashProcess{w.World.Process()} }

type crashProcess struct{ execenv.Process }

var errCrashed = errors.New("crashed after start")

func (p crashProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if err := p.Process.Start(ctx, key, c); err != nil {
		return err
	}
	return errCrashed
}
