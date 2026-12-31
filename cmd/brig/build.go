package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Emrebener/brig/internal/config"
	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/imagebuild"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

func runBuild(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "build", "brig build [--kernel]")
	newKernel := cmd.Bool("kernel", false, "build the guest kernel again too")
	if _, code, ok := cmd.parse(args, 0, 0); !ok {
		return code
	}
	if err := build(ctx, sys, *newKernel); err != nil {
		return sys.fail(err)
	}
	return 0
}

func build(ctx context.Context, sys system, newKernel bool) error {
	c, err := config.Load(config.Path(sys.getenv))
	if err != nil {
		return err
	}
	// Better to hear now than after a long build that it cannot be installed.
	var h helper.Helper
	if _, err := h.List(ctx); err != nil {
		return err
	}
	dir := cacheDir(sys)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	kernel := filepath.Join(dir, imagebuild.KernelName())
	if _, err := os.Stat(kernel); newKernel || errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(sys.stdout, "Building the guest kernel. This takes several minutes.")
		if err := imagebuild.Kernel(ctx, kernel, sys.stderr); err != nil {
			return err
		}
	}
	if err := h.Install(ctx, store.Kernel, kernel); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(dir, "vmlinux*")) // the pattern is good
	for _, path := range old {
		if path != kernel {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	base := filepath.Join(dir, "base.squashfs")
	fmt.Fprintln(sys.stdout, "Building the base image. The first time takes several minutes.")
	if err := imagebuild.Base(ctx, sys.getenv("HOME"), c, base, sys.stderr); err != nil {
		return err
	}
	info, err := os.Stat(base)
	if err != nil {
		return err
	}
	if err := h.Install(ctx, store.Image, base); err != nil {
		return err
	}
	// The helper has its own copy now.
	if err := os.Remove(base); err != nil {
		return err
	}
	fmt.Fprintf(sys.stdout, "The base image is ready: %d MB. New VMs use it.\n", info.Size()/1e6)
	vms, err := h.List(ctx)
	if err != nil {
		return err
	}
	return sayWhoKeepsOldImages(sys.stdout, vms)
}

// sayWhoKeepsOldImages names the VMs that are on another image than the newest,
// since each of those images takes its space on the disk.
func sayWhoKeepsOldImages(w io.Writer, vms []spec.VM) error {
	var old []string
	for _, vm := range vms {
		if !vm.OnNewestImage {
			old = append(old, vm.Name)
		}
	}
	if len(old) == 0 {
		return nil
	}
	_, err := fmt.Fprintf(w, "These VMs stay on an older image, which keeps it on the disk: %s.\n"+
		"To move one to the new image, push your work and make the VM again.\n", strings.Join(old, ", "))
	return err
}

// cacheDir is where builds and downloads go. All of it can be made again.
func cacheDir(sys system) string {
	dir := sys.getenv("XDG_CACHE_HOME")
	if dir == "" {
		dir = filepath.Join(sys.getenv("HOME"), ".cache")
	}
	return filepath.Join(dir, "brig")
}
