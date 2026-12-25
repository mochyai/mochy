//go:build windows

package main

import "golang.org/x/sys/windows"

// privileged reports running elevated, as an administrator.
func privileged() bool { return windows.GetCurrentProcessToken().IsElevated() }
