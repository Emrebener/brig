package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"

	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/hostsys"
)

// Firecracker's release, and how brig finds itself. Tests change them.
var (
	archiveURL = hostsys.ArchiveURL
	archiveSum = hostsys.ArchiveSum
	executable = os.Executable
)

var archiveName = path.Base(hostsys.ArchiveURL)

const setupText = `This installs the part of brig that runs as root:

  /usr/local/lib/brig/brig-helper           starts and stops VMs
  /etc/sudoers.d/brig                       lets you call it without a password
  /etc/systemd/system/brig-vm@.service      one VM
  /etc/systemd/system/brig-net@.service     its network
  /etc/systemd/journald@brig.conf           a small journal for their consoles
  /etc/sysusers.d/brig.conf                 the user brig-net, for the network
  /var/lib/brig                             Firecracker, images, and the VMs

Now sudo asks for your password.
`

func runSetup(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "setup", "brig setup")
	if _, code, ok := cmd.parse(args, 0, 0); !ok {
		return code
	}
	if err := setup(ctx, sys); err != nil {
		return sys.fail(err)
	}
	return 0
}

func setup(ctx context.Context, sys system) error {
	self, err := executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	program := filepath.Join(filepath.Dir(self), "brig-helper")
	if _, err := os.Stat(program); err != nil {
		return fmt.Errorf("brig-helper is not beside brig: build both with make build: %w", err)
	}
	archive := filepath.Join(cacheDir(sys), archiveName)
	if sum, err := helper.Sum(archive); err != nil || sum != archiveSum {
		fmt.Fprintln(sys.stdout, "Downloading Firecracker.")
		if err := download(ctx, archiveURL, archive, archiveSum); err != nil {
			return fmt.Errorf("cannot download Firecracker: %w", err)
		}
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprint(sys.stdout, setupText)
	sudo := exec.CommandContext(ctx, "sudo", program, "setup")
	sudo.Stdin, sudo.Stdout, sudo.Stderr = f, sys.stdout, sys.stderr
	if err := sudo.Run(); err != nil {
		return fmt.Errorf("the root part is not installed: %w", err)
	}
	fmt.Fprintln(sys.stdout, "Done.")
	return nil
}

// download puts a file with that checksum at path, or nothing.
func download(ctx context.Context, url, path, sum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers %s", url, resp.Status)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".download-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename there is none
	_, err = io.Copy(f, resp.Body)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if got, err := helper.Sum(f.Name()); err != nil || got != sum {
		return fmt.Errorf("the file has the checksum %s, not %s", got, sum)
	}
	return os.Rename(f.Name(), path)
}
