package fstool

import (
	"golang.org/x/sync/errgroup"

	"github.com/mochyai/mochy/internal/tools/app/toolbase"
)

// safeGo runs fn on g through toolbase.Recovered, so a panic fails the group,
// and cancels its context, instead of the process.
func safeGo(g *errgroup.Group, fn func() error) {
	g.Go(func() error { return toolbase.Recovered(fn) })
}
