package control

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Credentials dispatches by ref.Kind: sealed refs to sealed, env refs to
// env, deploy refs to deploy (the deployment configuration's Defaults).
// The providers know nothing of each other. Credentials and env are
// per-channel values, not a deployment axis (D-model-app-6); a deployment
// without env refs or deployment channels passes nil for them.
type Credentials struct {
	sealed, env, deploy CredentialSource
	sealer              CredentialSealer
}

func NewCredentials(sealed, env, deploy CredentialSource, sealer CredentialSealer) *Credentials {
	return &Credentials{sealed: sealed, env: env, deploy: deploy, sealer: sealer}
}

func (c *Credentials) Resolve(ctx context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	var src CredentialSource
	switch ref.Kind {
	case domain.RefSealed:
		src = c.sealed
	case domain.RefEnv:
		src = c.env
	case domain.RefDeploy:
		src = c.deploy
	}
	if src == nil {
		return kernel.Secret{}, fmt.Errorf("%w: kind %q", ErrUnsupportedRef, ref.Kind)
	}
	return src.Resolve(ctx, b, ref)
}

func (c *Credentials) Seal(ctx context.Context, b domain.Binding, plaintext kernel.Secret) (domain.CredentialRef, error) {
	if c.sealer == nil {
		return domain.CredentialRef{}, fmt.Errorf("%w: no sealer", ErrUnsupportedRef)
	}
	return c.sealer.Seal(ctx, b, plaintext)
}
