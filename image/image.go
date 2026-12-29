// Package image holds the recipe of the base image.
package image

import "embed"

//go:embed Dockerfile nvim-setup.lua all:rootfs
var Files embed.FS
