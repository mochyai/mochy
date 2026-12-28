// Package netdeadline sets relative I/O timeouts on network connections and
// HTTP response controllers without exposing wall-clock timestamps to callers.
//
// Only network, transport, data, and entry packages may import this package
// (enforced by archtest); domain and app layers must remain purely on
// kernel.Clock.
package netdeadline

import "time"

func deadlineAfter(d time.Duration) time.Time {
	now := time.Now()
	if d <= 0 {
		return now
	}
	return now.Add(d)
}

// SetReadTimeout sets c's read deadline to d from now (or immediately when d <= 0).
func SetReadTimeout(c interface{ SetReadDeadline(time.Time) error }, d time.Duration) error {
	return c.SetReadDeadline(deadlineAfter(d))
}

// SetWriteTimeout sets c's write deadline to d from now (or immediately when d <= 0).
func SetWriteTimeout(c interface{ SetWriteDeadline(time.Time) error }, d time.Duration) error {
	return c.SetWriteDeadline(deadlineAfter(d))
}

// WriteControlTimeout writes a WebSocket control frame bounded by d from now
// (or immediately when d <= 0).
func WriteControlTimeout(c interface {
	WriteControl(messageType int, data []byte, deadline time.Time) error
}, messageType int, data []byte, d time.Duration) error {
	return c.WriteControl(messageType, data, deadlineAfter(d))
}
