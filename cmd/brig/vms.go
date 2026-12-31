package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/sshconn"
	"github.com/Emrebener/brig/internal/store"
)

// keysDir holds what this side knows of a VM: the keys to it, and when it was
// last entered.
func keysDir(sys system, name string) string {
	dir := sys.getenv("XDG_DATA_HOME")
	if dir == "" {
		dir = filepath.Join(sys.getenv("HOME"), ".local", "share")
	}
	return filepath.Join(dir, "brig", "vms", name)
}

// find returns the VM with that name, or an error that lists the names there
// are.
func find(ctx context.Context, name string) (spec.VM, error) {
	vms, err := helper.Helper{}.List(ctx)
	if err != nil {
		return spec.VM{}, err
	}
	var names []string
	for _, vm := range vms {
		if vm.Name == name {
			return vm, nil
		}
		names = append(names, vm.Name)
	}
	if len(names) == 0 {
		return spec.VM{}, fmt.Errorf("there is no VM %q, and no other: make one with brig new", name)
	}
	return spec.VM{}, fmt.Errorf("there is no VM %q: there is %s", name, strings.Join(names, ", "))
}

// ready starts a VM if it is stopped, and returns when it lets its user in.
func ready(ctx context.Context, sys system, vm spec.VM) error {
	if !vm.Running {
		if free, ok := availableMiB(); ok && free < vm.MemoryMiB {
			fmt.Fprintf(sys.stderr, "brig: %s may use %s of memory, and only %s is available now.\n",
				vm.Name, size(vm.MemoryMiB), size(free))
		}
	}
	if free, ok := freeDisk(); ok && free < lowDisk {
		fmt.Fprintf(sys.stderr, "brig: only %s of this computer's disk is free. When it is full, programs in the VM get errors.\n", amount(free))
	}
	// Also when it runs: it may be stopping, and then this waits and starts it
	// again. If not, it does nothing.
	if err := (helper.Helper{}).Start(ctx, vm.Name); err != nil {
		return err
	}
	return sshconn.Wait(ctx, keysDir(sys, vm.Name), vm.Name, func() bool {
		now, err := find(ctx, vm.Name)
		return err != nil || now.Running
	})
}

// attached runs a program that takes over the terminal, and returns its exit
// code. It is not stopped when brig is asked to stop: Ctrl+C is for the guest.
func attached(sys system, line []string) (int, error) {
	cmd := exec.Command(line[0], line[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = sys.stdin, sys.stdout, sys.stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}

// sshFailed is ssh's exit code when it is ssh that failed, and not what it ran.
const sshFailed = 255

// shell opens a shell in a VM, in its repository if it has one.
func shell(sys system, name string, forwards []int) error {
	dir := keysDir(sys, name)
	_ = os.WriteFile(filepath.Join(dir, enteredMark), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	code, err := attached(sys, sshconn.SSH(dir, name, forwards, true, "cd ~/"+name+" 2>/dev/null || cd; exec bash -l"))
	if err != nil {
		return err
	}
	if code == sshFailed {
		return fmt.Errorf("the connection to %s ended: brig enter %[1]s opens a new one", name)
	}
	return nil // how the shell itself ended is the user's business
}

const enteredMark = "entered"

// availableMiB is the memory that programs could still get.
func availableMiB() (int, bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "MemAvailable:" {
			kib, err := strconv.Atoi(f[1])
			return kib / 1024, err == nil
		}
	}
	return 0, false
}

// lowDisk is when it is time to say something. VMs' disks grow as they are
// used, so together they can want more than there is.
const lowDisk = 5e9

// freeDisk is the space left for VMs, in bytes. Tests change it.
var freeDisk = func() (int64, bool) {
	var fs unix.Statfs_t
	if err := unix.Statfs(store.Default, &fs); err != nil {
		return 0, false
	}
	return int64(fs.Bavail) * fs.Bsize, true
}

// size writes an amount in MiB.
func size(mib int) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GB", mib/1024)
	}
	if mib > 10240 {
		return fmt.Sprintf("%.1f GB", float64(mib)/1024)
	}
	return fmt.Sprintf("%d MB", mib)
}
