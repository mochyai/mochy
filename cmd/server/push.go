package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/apns"
	"github.com/mochyai/mochy/internal/push/relay"
)

// pushConfig resolves optional direct APNs and stateless wake relay settings
// from environment variables. When none are set, it returns (nil, nil) so push
// remains completely disabled.
func pushConfig(getenv func(string) string) (*wire.PushConfig, error) {
	keyID := strings.TrimSpace(getenv("MOCHY_APNS_KEY_ID"))
	teamID := strings.TrimSpace(getenv("MOCHY_APNS_TEAM_ID"))
	bundleID := strings.TrimSpace(getenv("MOCHY_APNS_BUNDLE_ID"))
	rawKey := strings.TrimSpace(getenv("MOCHY_APNS_PRIVATE_KEY"))
	keyFile := strings.TrimSpace(getenv("MOCHY_APNS_KEY_FILE"))
	hasAPNs := keyID != "" || teamID != "" || bundleID != "" || rawKey != "" || keyFile != ""

	relayURL := strings.TrimSpace(getenv("MOCHY_PUSH_RELAY_URL"))
	relayToken := strings.TrimSpace(getenv("MOCHY_PUSH_RELAY_TOKEN"))
	serveRaw := strings.TrimSpace(getenv("MOCHY_PUSH_RELAY_SERVE"))
	serveBearer := strings.TrimSpace(getenv("MOCHY_PUSH_RELAY_BEARER_TOKEN"))

	var serveRelay bool
	if serveRaw != "" {
		b, err := strconv.ParseBool(serveRaw)
		if err != nil {
			return nil, fmt.Errorf("%w: MOCHY_PUSH_RELAY_SERVE: %w", domain.ErrInvalidConfig, err)
		}
		serveRelay = b
	}

	if !hasAPNs && relayURL == "" && !serveRelay {
		return nil, nil
	}

	out := &wire.PushConfig{}
	if hasAPNs {
		if rawKey == "" && keyFile != "" {
			b, err := os.ReadFile(keyFile)
			if err != nil {
				return nil, fmt.Errorf("%w: MOCHY_APNS_KEY_FILE: %w", domain.ErrInvalidConfig, err)
			}
			rawKey = strings.TrimSpace(string(b))
		}
		out.APNs = &apns.Config{
			KeyID:         keyID,
			TeamID:        teamID,
			BundleID:      bundleID,
			PrivateKeyPEM: kernel.NewSecret(rawKey),
		}
	}
	if relayURL != "" {
		relayCfg := &relay.ClientConfig{EndpointURL: relayURL}
		if relayToken != "" {
			relayCfg.BearerToken = kernel.NewSecret(relayToken)
		}
		out.Relay = relayCfg
	}
	if serveRelay {
		var bearer kernel.Secret
		if serveBearer != "" {
			bearer = kernel.NewSecret(serveBearer)
		}
		out.ServeRelay = &relay.ServerConfig{BearerToken: bearer}
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}
