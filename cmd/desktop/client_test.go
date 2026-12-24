//go:build darwin || linux || windows

package main

import (
	"net/http"
	"time"
)

// testClient is the client every test here uses against the server it
// started: http.DefaultClient has no timeout, so a handler that never
// answers would hold the test until the package timeout.
var testClient = &http.Client{Timeout: 30 * time.Second}
