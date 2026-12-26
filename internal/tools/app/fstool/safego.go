package fstool

import (
	"golang.org/x/sync/errgroup"

	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

// recovered runs fn and turns a panic in it into an error, logged once
// with its stack.
func recovered(fn func() error) error { return toolbase.Recovered(fn) }

// safeGo runs fn on g through recovered, so a panic fails the group, and
// cancels its context, instead of the process.
func safeGo(g *errgroup.Group, fn func() error) {
	g.Go(func() error { return recovered(fn) })
}
