//go:build !(darwin || linux || windows)

// Command desktop is the desktop form; its local machine executor runs
// only on darwin, linux and windows.
package main

import (
	"fmt"
	"os"
	"runtime"
)

func main() {
	fmt.Fprintf(os.Stderr, "desktop: %s is not supported; the local machine executor runs on darwin, linux and windows only\n", runtime.GOOS)
	os.Exit(1)
}
