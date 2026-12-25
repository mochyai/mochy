//go:build unix

package main

import "os"

// privileged reports running as root.
func privileged() bool { return os.Geteuid() == 0 }
