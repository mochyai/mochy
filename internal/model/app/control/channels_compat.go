package control

import (
	"context"
	"errors"
	"fmt"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/model/domain"
)

func applyCompat(c *domain.Channel, in CreateChannelInput) error {
	if in.ClientKey != "" {
		if err := c.SetClientKey(in.ClientKey); err != nil {
			return invalid(err)
		}
	}
	if in.Formats != nil {
		if err := c.SetFormats(in.Formats); err != nil {
			return err
		}
	}
	if in.InlineImages {
		if err := c.SetInlineImages(true); err != nil {
			return err
		}
	}
	if len(in.Endpoints) > 0 {
		if err := c.SetEndpoints(in.Endpoints); err != nil {
			return err
		}
	}
	if !in.RoutingOverrides.Empty() {
		if err := c.SetRoutingOverrides(in.RoutingOverrides); err != nil {
			return err
		}
	}
	if in.BalanceAdapter != "" {
		if err := c.SetBalanceAdapter(in.BalanceAdapter); err != nil {
			return err
		}
	}
	if in.Disabled {
		return c.Disable()
	}
	return nil
}

func updateCompat(c *domain.Channel, in UpdateChannelInput) error {
	if in.Name != nil {
		if err := c.Rename(*in.Name); err != nil {
			return err
		}
	}
	if in.Formats != nil {
		if err := c.SetFormats(in.Formats); err != nil {
			return err
		}
	}
	if in.Endpoints != nil {
		if err := c.SetEndpoints(*in.Endpoints); err != nil {
			return err
		}
	}
	if in.InlineImages != nil {
		if err := c.SetInlineImages(*in.InlineImages); err != nil {
			return err
		}
	}
	if in.RoutingOverrides != nil {
		if err := c.SetRoutingOverrides(*in.RoutingOverrides); err != nil {
			return err
		}
	}
	return nil
}

// AddUnlinked keeps an upstream id on the channel without a catalog model
// (main #154); one it already keeps is domain.ErrDuplicateBinding.
func (s *Channels) AddUnlinked(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int,
	b domain.UnlinkedBinding) (ChannelView, error) {
	return s.apply(ctx, scope, id, version, func(c *domain.Channel) error { return c.AddUnlinked(b) })
}

func (s *Channels) SetUnlinkedFormats(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int,
	upstream string, fs domain.FormatSet) (ChannelView, error) {
	return s.apply(ctx, scope, id, version, func(c *domain.Channel) error { return c.SetUnlinkedFormats(upstream, fs) })
}

func (s *Channels) RemoveUnlinked(ctx context.Context, scope domain.Scope, id domain.ChannelID, version int,
	upstream string) (ChannelView, error) {
	return s.apply(ctx, scope, id, version, func(c *domain.Channel) error { return c.RemoveUnlinked(upstream) })
}

// checkMachine refuses a machine location whose machine is not the
// owner's; an unbound one names no machine to check.
func (s *Channels) checkMachine(ctx context.Context, scope domain.Scope, loc domain.Location) error {
	return checkMachine(ctx, s.machines, scope, loc)
}

func checkMachine(ctx context.Context, m Machines, scope domain.Scope, loc domain.Location) error {
	if loc.Kind != egressdomain.LocationMachine || loc.Unbound() {
		return nil
	}
	_, err := machineOnline(ctx, m, scope.Owner(), loc.Machine)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: machine %s", ErrNotFound, loc.Machine)
	}
	return err
}
