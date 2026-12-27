// Package worker registers the push delivery background work kind.
package worker

import (
	"time"

	"github.com/mochyai/mochy/internal/push/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const deliverConcurrency = 8

var deliverSpec = workdomain.KindSpec{
	MaxAttempts: 3,
	Timeout:     30 * time.Second,
	Retention:   10 * time.Minute,
	Backoff:     workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: 30 * time.Second},
}

// Kinds registers push.deliver on svc.
func Kinds(svc *app.Service) []workapp.KindReg {
	return []workapp.KindReg{
		{
			Name:          app.KindDeliver,
			Spec:          deliverSpec,
			MaxConcurrent: deliverConcurrency,
			Handler:       workapp.HandlerFunc(svc.Deliver),
		},
	}
}
