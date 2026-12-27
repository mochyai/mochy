package domain

import (
	"cmp"
	"slices"
)

// UnlinkedBinding is an upstream model id a channel keeps without serving
// any catalog model with it (main #154): the owner added it alone, or the
// catalog model it served was deleted. Resolution never reads it.
type UnlinkedBinding struct {
	Upstream string
	Formats  FormatSet
}

// FormatsSet records that a channel's listed formats changed; the
// repository narrows the formats of the channel's model bindings with it.
type FormatsSet struct {
	ChannelEvent
	Formats []Format
}

func (FormatsSet) modelEvent() {}

// NarrowFormats is a binding's formats after its channel lists channel
// (old cascadeBindingFormats): the formats still listed, or the channel's
// first format when none is. The zero set, all of the channel's formats,
// stays zero.
func NarrowFormats(binding FormatSet, channel []Format) FormatSet {
	if binding == 0 || len(channel) == 0 {
		return binding
	}
	var out FormatSet
	for _, f := range channel {
		if binding.Has(f) {
			s, _ := NewFormatSet([]Format{f}) // f came from validated channel formats
			out |= s
		}
	}
	if out == 0 {
		out, _ = NewFormatSet(channel[:1]) // channel[:1] is non-empty and validated
	}
	return out
}

// Unlinked lists the channel's unlinked ids by upstream.
func (c *Channel) Unlinked() []UnlinkedBinding { return slices.Clone(c.unlinked) }

// AddUnlinked keeps upstream on the channel; an id it already keeps
// unlinked is ErrDuplicateBinding.
func (c *Channel) AddUnlinked(b UnlinkedBinding) error {
	if err := c.live(); err != nil {
		return err
	}
	if b.Upstream == "" {
		return ErrInvalidUpstream
	}
	if !b.Formats.SubsetOf(c.formats) {
		return ErrBindingFormatsNotSubset
	}
	if c.unlinkedIndex(b.Upstream) >= 0 {
		return ErrDuplicateBinding
	}
	c.unlinked = append(c.unlinked, b)
	slices.SortFunc(c.unlinked, func(x, y UnlinkedBinding) int { return cmp.Compare(x.Upstream, y.Upstream) })
	c.record(func(e ChannelEvent) Event { return ChannelUpdated{e} })
	return nil
}

// SetUnlinkedFormats sets the formats of the unlinked id upstream.
func (c *Channel) SetUnlinkedFormats(upstream string, fs FormatSet) error {
	if err := c.live(); err != nil {
		return err
	}
	i := c.unlinkedIndex(upstream)
	if i < 0 {
		return ErrBindingNotFound
	}
	if !fs.SubsetOf(c.formats) {
		return ErrBindingFormatsNotSubset
	}
	c.unlinked[i].Formats = fs
	c.record(func(e ChannelEvent) Event { return ChannelUpdated{e} })
	return nil
}

// RemoveUnlinked drops the unlinked id upstream.
func (c *Channel) RemoveUnlinked(upstream string) error {
	if err := c.live(); err != nil {
		return err
	}
	i := c.unlinkedIndex(upstream)
	if i < 0 {
		return ErrBindingNotFound
	}
	c.unlinked = slices.Delete(c.unlinked, i, i+1)
	c.record(func(e ChannelEvent) Event { return ChannelUpdated{e} })
	return nil
}

func (c *Channel) unlinkedIndex(upstream string) int {
	return slices.IndexFunc(c.unlinked, func(b UnlinkedBinding) bool { return b.Upstream == upstream })
}
