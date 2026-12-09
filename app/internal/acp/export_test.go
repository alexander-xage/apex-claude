package acp

import "time"

// SetShutdownTimings shortens Close's grace periods for a test and returns a restore func.
func SetShutdownTimings(close, term, drain time.Duration) (restore func()) {
	c, t, d := closeGrace, termGrace, drainTimeout
	closeGrace, termGrace, drainTimeout = close, term, drain
	return func() { closeGrace, termGrace, drainTimeout = c, t, d }
}
