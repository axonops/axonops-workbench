//go:build !dev

package main

import (
	"embed"
	"errors"
	"io/fs"
)

// embeddedFS holds the renderer tree a packaged build serves: renderer/,
// custom_modules/renderer, the shared module, localization/, the npm packages
// the pages fetch and package.json. `make -C go stage-assets` fills
// embedded/ from the source tree (go:embed cannot reach outside the module);
// the folder is not in git except for its placeholder. A dev build does not
// embed it and reads the source tree instead.
//
//go:embed all:embedded
var embeddedFS embed.FS

// embeddedEntry is the page every packaged tree must have.
const embeddedEntry = "renderer/views/index.html"

// assetSource is the embedded tree. A binary built before the tree was staged
// refuses to start rather than serve an empty window.
func assetSource() (assetSrc, error) {
	sub, err := fs.Sub(embeddedFS, "embedded")
	if err != nil {
		return assetSrc{}, err
	}
	if _, err := fs.Stat(sub, embeddedEntry); err != nil {
		return assetSrc{}, errors.New("this build has no embedded renderer: build it with `make -C go release` (or use a -tags dev build)")
	}
	return embedSrc(sub), nil
}
