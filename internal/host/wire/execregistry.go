package wire

import (
	"fmt"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
)

// newExecRegistry holds machine under envapp.MachineProvider and the
// plan's sandbox provider, built by cat.Exec from the plan's config.
func newExecRegistry(machine execenv.Driver, cat app.ProviderCatalog, plan hostdomain.DeploymentPlan) (execenv.Registry, error) {
	if machine.Provisioner == nil {
		return nil, fmt.Errorf("wire: machine provider missing Provisioner")
	}
	r := execenv.Registry{envapp.MachineProvider: machine}
	if plan.Sandbox == "" {
		return r, nil
	}
	id := string(plan.Sandbox)
	if id == envapp.MachineProvider {
		return nil, fmt.Errorf("wire: sandbox provider %q collides", id)
	}
	d, err := cat.Exec[plan.Sandbox](plan)
	if err != nil {
		return nil, fmt.Errorf("wire: sandbox provider %q: %w", id, err)
	}
	if d.Provisioner == nil {
		return nil, fmt.Errorf("wire: sandbox provider %q missing Provisioner", id)
	}
	r[id] = d
	return r, nil
}
