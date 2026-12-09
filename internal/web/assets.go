package web

import (
	"embed"
	"fmt"
	"io/fs"
)

// dist/page is written by `make web`. dist/.gitkeep keeps the embed valid in
// a checkout where the page was never built, such as the devbox.
//
//go:embed all:dist
var dist embed.FS

func Assets() (fs.FS, error) {
	page, err := fs.Sub(dist, "dist/page")
	if err != nil {
		return nil, fmt.Errorf("open embedded page: %w", err)
	}
	return page, nil
}
