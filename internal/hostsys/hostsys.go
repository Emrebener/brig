// Package hostsys is what brig adds to the computer it runs on: systemd units,
// a user, a sudo rule, and Firecracker itself. It also starts and stops VMs, by
// way of systemd.
package hostsys

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

//go:embed all:files
var files embed.FS

// HelperPath is where the helper is installed. Only root can write there.
const HelperPath = "/usr/local/lib/brig/brig-helper"

// ArchiveURL is Firecracker's own release: a static program, which the jailer
// needs. ArchiveSum is its SHA-256.
const ArchiveURL = "https://github.com/firecracker-microvm/firecracker/releases/download/v" + jail.Version +
	"/firecracker-v" + jail.Version + "-x86_64.tgz"

const ArchiveSum = "400ed33374acad0ab938d0462bfcc4b86a972ea0ae36c8caaab2cf9dc9df5d4a"

// archiveSum is what Setup goes by. Only tests change it.
var archiveSum = ArchiveSum

const maxArchive = 64 << 20

// Runner runs a command and returns what it says.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Exec is the Runner of a real system.
func Exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// System is a computer. Root is in front of all its paths but the store's, and
// empty outside of tests.
type System struct {
	Root string
	Run  Runner
}

func (sys System) run(ctx context.Context, name string, args ...string) error {
	if out, err := sys.Run(ctx, name, args...); err != nil {
		return fmt.Errorf("%s failed: %w: %s", name, err, bytes.TrimSpace(out))
	}
	return nil
}

// Setup installs everything that brig needs root for. self is the helper to
// install, user who may call it, and archive Firecracker's release. It can run
// again at any time, also while VMs run.
func (sys System) Setup(ctx context.Context, s store.Store, user, self string, archive io.Reader) error {
	// Everything that can be wrong comes before anything is changed.
	rule, err := sudoRule(user)
	if err != nil {
		return err
	}
	programs, err := unpack(archive)
	if err != nil {
		return err
	}
	helper, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := sys.checkRule(ctx, rule); err != nil {
		return err
	}

	if err := s.Init(); err != nil {
		return err
	}
	for name, data := range programs {
		if err := replace(filepath.Join(jail.Binaries(s), name), data, 0o755); err != nil {
			return err
		}
	}
	users := filepath.Join(sys.Root, "/etc/sysusers.d/brig.conf")
	for path, from := range map[string]string{
		"/etc/systemd/system/brig-net@.service": "files/brig-net@.service",
		"/etc/systemd/system/brig-vm@.service":  "files/brig-vm@.service",
		"/etc/systemd/journald@brig.conf":       "files/journald.conf",
		"/etc/sysusers.d/brig.conf":             "files/sysusers.conf",
	} {
		data, err := files.ReadFile(from)
		if err != nil {
			return err
		}
		if err := replace(filepath.Join(sys.Root, path), data, 0o644); err != nil {
			return err
		}
	}
	if err := replace(filepath.Join(sys.Root, HelperPath), helper, 0o755); err != nil {
		return err
	}
	if err := sys.run(ctx, "systemd-sysusers", users); err != nil {
		return err
	}
	if err := sys.run(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	// Last, when what it allows is in place.
	return replace(filepath.Join(sys.Root, "/etc/sudoers.d/brig"), rule, 0o440)
}

var plainUser = regexp.MustCompile(`\A[a-z_][a-z0-9_-]{0,31}\z`)

// sudoRule lets user call the helper, and nothing else.
func sudoRule(user string) ([]byte, error) {
	if !plainUser.MatchString(user) || user == "root" {
		return nil, fmt.Errorf("cannot give the user %q the right to call brig-helper: run brig setup as an ordinary user", user)
	}
	data, err := files.ReadFile("files/sudoers")
	return bytes.Replace(data, []byte("\nUSER "), []byte("\n"+user+" "), 1), err
}

// checkRule asks sudo's own checker. A mistake in sudoers.d can lock everyone
// out of sudo.
func (sys System) checkRule(ctx context.Context, rule []byte) error {
	f, err := os.CreateTemp("", "brig-sudoers-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(rule); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Close(); err != nil {
		return err
	}
	return sys.run(ctx, "visudo", "-c", "-f", f.Name())
}

// unpack takes Firecracker and its jailer out of the release, if the release is
// the one that brig knows.
func unpack(archive io.Reader) (map[string][]byte, error) {
	data, err := io.ReadAll(io.LimitReader(archive, maxArchive+1))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != archiveSum {
		return nil, fmt.Errorf("this is not Firecracker %s: its checksum is %s, not %s", jail.Version, got, archiveSum)
	}
	zip, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	programs := map[string][]byte{}
	for tape := tar.NewReader(zip); ; {
		h, err := tape.Next()
		if err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		for _, name := range []string{"firecracker", "jailer"} {
			if h.Name == fmt.Sprintf("release-v%s-x86_64/%s-v%[1]s-x86_64", jail.Version, name) {
				if programs[name], err = io.ReadAll(tape); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, name := range []string{"firecracker", "jailer"} {
		if programs[name] == nil {
			return nil, fmt.Errorf("there is no %s in Firecracker's release", name)
		}
	}
	return programs, nil
}

// replace puts a whole new file in the place of path. A program that is running
// keeps the old one.
func replace(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".brig-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename there is none
	_, err = f.Write(data)
	if err := errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func vmUnit(name string) string  { return "brig-vm@" + name + ".service" }
func netUnit(name string) string { return "brig-net@" + name + ".service" }

// overhead is what Firecracker may take on top of the guest's memory, the
// host's cache for its files included.
const overheadMiB = 128

// Start starts a VM, or does nothing if it runs. The guest is then booting.
func (sys System) Start(ctx context.Context, vm spec.VM) error {
	unit, memory := vmUnit(vm.Name), vm.MemoryMiB+overheadMiB
	if err := sys.run(ctx, "systemctl", "set-property", "--runtime", unit, fmt.Sprintf("MemoryMax=%dM", memory),
		fmt.Sprintf("MemorySwapMax=%dM", memory), fmt.Sprintf("CPUQuota=%d%%", vm.VCPUs*100)); err != nil {
		return err
	}
	if _, err := sys.Run(ctx, "systemctl", "start", unit); err != nil {
		return fmt.Errorf("%s does not start: see journalctl --namespace=+brig -u brig-vm@%[1]s -u brig-net@%[1]s", vm.Name)
	}
	return nil
}

// Stop stops a VM and its network, and waits until both are gone.
func (sys System) Stop(ctx context.Context, name string) error {
	return sys.run(ctx, "systemctl", "stop", vmUnit(name), netUnit(name))
}

// Forget removes the limits that Start gave to a VM.
func (sys System) Forget(ctx context.Context, name string) error {
	return sys.run(ctx, "systemctl", "revert", vmUnit(name))
}

// Usage fills in which VMs run, and the memory they take on this computer.
func (sys System) Usage(ctx context.Context, vms []spec.VM) error {
	if len(vms) == 0 {
		return nil
	}
	args := []string{"show", "--property=Id,ActiveState,ControlGroup"}
	for _, vm := range vms {
		args = append(args, vmUnit(vm.Name))
	}
	out, err := sys.Run(ctx, "systemctl", args...)
	if err != nil {
		return fmt.Errorf("systemctl show failed: %w: %s", err, bytes.TrimSpace(out))
	}
	units := map[string]map[string]string{}
	for block := range strings.SplitSeq(string(out), "\n\n") {
		unit := map[string]string{}
		for line := range strings.Lines(block) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			unit[key] = value
		}
		units[unit["Id"]] = unit
	}
	for i := range vms {
		unit := units[vmUnit(vms[i].Name)]
		state := unit["ActiveState"]
		vms[i].Running = state != "" && state != "inactive" && state != "failed"
		if group := unit["ControlGroup"]; vms[i].Running && group != "" {
			vms[i].MemoryUsed = anonymous(filepath.Join(sys.Root, "/sys/fs/cgroup", group, "memory.stat"))
		}
	}
	return nil
}

// anonymous reads how much memory a cgroup really holds, without the cache of
// files, which the kernel takes back when it needs to. A VM that has just
// stopped has none.
func anonymous(path string) int64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(data)) {
		if n, ok := strings.CutPrefix(line, "anon "); ok {
			used, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
			return used
		}
	}
	return 0
}
