//go:build !embed_bridge

package main

import "io/fs"

var localBridgeBinaries fs.FS
