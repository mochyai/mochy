//go:build darwin || linux || windows

package main

import (
	"embed"
	"fmt"
	"io/fs"
)

// frontendFiles is the built frontend scripts/desktop/build.sh copies into
// frontend/; a plain go build embeds only the placeholder there.
//
//go:embed all:frontend
var frontendFiles embed.FS

// frontend is the embedded frontend, nil when this build has none.
func frontend() fs.FS {
	sub, err := fs.Sub(frontendFiles, "frontend")
	if err == nil {
		_, err = fs.Stat(sub, "index.html")
	}
	if err != nil {
		fmt.Fprintf(stderr, "desktop: built without the frontend (%v); scripts/desktop/build.sh embeds it\n", err)
		return nil
	}
	return sub
}
