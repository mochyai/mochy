package wire

import (
	"log/slog"

	"github.com/mochyai/mochy/internal/push/apns"
	pushapp "github.com/mochyai/mochy/internal/push/app"
	pushdata "github.com/mochyai/mochy/internal/push/data"
	"github.com/mochyai/mochy/internal/push/relay"
)

func (s *stack) buildPush(cfg *PushConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if cfg == nil || (cfg.APNs == nil && cfg.Relay == nil) {
		return nil
	}

	var sender pushapp.Sender
	switch {
	case cfg.APNs != nil:
		client, err := apns.New(*cfg.APNs, s.Clock, nil)
		if err != nil {
			return err
		}
		sender = client
		if cfg.ServeRelay != nil {
			s.PushRelay = relay.NewHandler(*cfg.ServeRelay, client, s.Clock, slog.Default())
		}
	case cfg.Relay != nil:
		client, err := relay.NewClient(*cfg.Relay, nil)
		if err != nil {
			return err
		}
		sender = client
	}

	s.Push = pushapp.New(pushapp.Deps{
		Store:    pushdata.New(s.DB),
		Sender:   sender,
		Work:     s.Queue,
		Runs:     s.Runs,
		Branches: s.branchAccess(),
		Hints:    s.DB.Hints(),
		Clock:    s.Clock,
		Log:      slog.Default(),
	})
	return nil
}
