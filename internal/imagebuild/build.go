// Package imagebuild builds the base image and the guest kernel. Docker does the
// work, and only here: no VM ever runs in it.
package imagebuild

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Emrebener/brig/image"
	"github.com/Emrebener/brig/internal/config"
	"github.com/Emrebener/brig/kernel"
)

// packer is an image with mksquashfs in it, so that the host needs none.
const (
	packer           = "brig-packer"
	packerDockerfile = "FROM alpine:3\nRUN apk add --no-cache squashfs-tools\n"
)

// Base builds the base image and writes it to out, as one squashfs file. The
// file is replaced only by a whole new one.
func Base(ctx context.Context, home string, c config.Config, out string, log io.Writer) error {
	log = &lockedWriter{w: log}
	dir, err := os.MkdirTemp(filepath.Dir(out), ".build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := prepare(home, c, dir); err != nil {
		return err
	}

	tools := docker(ctx, log, "buildx", "build", "--quiet", "--load", "--tag", packer, "-")
	tools.Stdin = strings.NewReader(packerDockerfile)
	if err := tools.Run(); err != nil {
		return fmt.Errorf("cannot build the packing tool: %w", err)
	}

	// The build's result goes straight from one program to the other. It never
	// becomes a Docker image, which would take its size on the disk again.
	part := out + ".part"
	defer os.Remove(part)
	defer forget(ctx, log)
	build := docker(ctx, log, "buildx", "build", "--pull", "--no-cache", "--progress", "plain", "--output", "type=tar,dest=-", dir)
	pack := docker(ctx, log, "run", "--rm", "--interactive", "--network", "none", "--memory", "1g",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--volume", filepath.Dir(part)+":/out",
		packer, "mksquashfs", "-", "/out/"+filepath.Base(part), "-tar", "-comp", "zstd",
		"-processors", "4", "-mem", "512M", "-noappend", "-no-progress", "-quiet")
	pack.Stdout = log
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	build.Stdout, pack.Stdin = write, read
	if err := pack.Start(); err != nil {
		read.Close()
		write.Close()
		return err
	}
	buildErr := build.Run()
	read.Close()
	write.Close() // the end of the packer's input
	packErr := pack.Wait()
	if buildErr != nil {
		return fmt.Errorf("the build of the base image failed: %w", buildErr)
	}
	if packErr != nil {
		return fmt.Errorf("the base image cannot be packed: %w", packErr)
	}
	return os.Rename(part, out)
}

// prepare fills dir with what the build needs.
func prepare(home string, c config.Config, dir string) error {
	if err := os.CopyFS(dir, image.Files); err != nil {
		return err
	}
	if own := c.Image.Dockerfile; own != "" {
		if rest, ok := strings.CutPrefix(own, "~/"); ok {
			own = filepath.Join(home, rest)
		}
		data, err := os.ReadFile(own)
		if err != nil {
			return fmt.Errorf("cannot read the Dockerfile that the config names: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), data, 0o644); err != nil {
			return err
		}
	}
	files := filepath.Join(dir, "home")
	if err := os.Mkdir(files, 0o755); err != nil {
		return err
	}
	return stage(home, c.Image.Copy, files)
}

// KernelName is a file name for the kernel that brig builds now. It changes with
// the recipe, so that a new brig does not take an old kernel for its own.
func KernelName() string { return kernelName(kernel.Files) }

func kernelName(recipe fs.FS) string {
	sum := sha256.New()
	_ = fs.WalkDir(recipe, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := fs.ReadFile(recipe, path)
			fmt.Fprintf(sum, "%s %d\n%s", path, len(data), data)
		}
		return nil
	})
	return fmt.Sprintf("vmlinux-%x", sum.Sum(nil)[:6])
}

// Kernel builds the guest kernel and writes it to out.
func Kernel(ctx context.Context, out string, log io.Writer) error {
	dir, err := os.MkdirTemp(filepath.Dir(out), ".build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	recipe, result := filepath.Join(dir, "recipe"), filepath.Join(dir, "result")
	if err := errors.Join(os.CopyFS(recipe, kernel.Files), os.Mkdir(result, 0o755)); err != nil {
		return err
	}
	defer forget(ctx, log)
	build := docker(ctx, log, "buildx", "build", "--progress", "plain", "--output", "type=local,dest="+result, recipe)
	build.Stdout = log
	if err := build.Run(); err != nil {
		return fmt.Errorf("the build of the kernel failed: %w", err)
	}
	return os.Rename(filepath.Join(result, "vmlinux"), out)
}

// forget deletes what Docker keeps of brig's own builds, several GB each time.
// It would be of no use: a build is there to get new versions of everything, so
// it starts from nothing. Other builds keep what they left, but for the Arch
// Linux base image, which they may have to download again.
func forget(ctx context.Context, log io.Writer) {
	// In this order, since a step stays as long as one is built on it.
	for _, mark := range []string{"brig-image", "library/archlinux:base", "cdn.kernel.org/pub/linux/kernel", "firecracker-microvm/firecracker"} {
		// Not a reason to fail, or to stop when the build was stopped.
		_ = docker(context.WithoutCancel(ctx), log, "buildx", "prune", "--force", "--filter", "description~="+mark).Run()
	}
}

// lockedWriter lets the two halves of a build write to one log.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func docker(ctx context.Context, log io.Writer, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stderr = log
	return cmd
}
