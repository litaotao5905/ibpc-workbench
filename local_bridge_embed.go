//go:build embed_bridge

package main

import (
	"embed"
	"io/fs"
)

//go:embed bridge-bin/ibpc-local-bridge-*
var localBridgeArtifacts embed.FS

var localBridgeBinaries, _ = fs.Sub(localBridgeArtifacts, "bridge-bin")
