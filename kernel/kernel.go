// Package kernel holds the recipe of the guest kernel.
package kernel

import "embed"

//go:embed Dockerfile brig.config
var Files embed.FS
