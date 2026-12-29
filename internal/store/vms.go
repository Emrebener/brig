package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/vmname"
)

// VMs run as the user IDs from FirstUID on, each as one of its own.
const (
	FirstUID = 870000
	MaxVMs   = 1000
)

// guestUID is the user "dev" in the guest.
const guestUID = 1000

const (
	record  = "vm.json"
	disk    = "disk.ext4"
	newMark = ".new-" // in front of the name while a VM is being made
	oldMark = ".old-" // and while it is being removed
)

// Dir is the folder of a VM, and Disk its disk.
func (s Store) Dir(name string) string  { return filepath.Join(s.Root, "vms", name) }
func (s Store) Disk(name string) string { return filepath.Join(s.Dir(name), disk) }

// Create makes a VM on the newest image and kernel. Either the whole VM is
// there afterwards, or nothing of it.
func (s Store) Create(ctx context.Context, c spec.Create, now time.Time) (vm spec.VM, err error) {
	if err := vmname.Check(c.Name); err != nil {
		return spec.VM{}, err
	}
	err = s.locked(func() error {
		if _, err := os.Lstat(s.Dir(c.Name)); err == nil {
			return fmt.Errorf("%s: %w", c.Name, ErrExists)
		}
		vm = spec.VM{Create: c, Created: now}
		vm.HostKey = "" // it is on the disk, and nowhere else
		var err error
		if vm.Image, err = s.Newest(Image); err != nil {
			return err
		}
		if vm.Kernel, err = s.Newest(Kernel); err != nil {
			return err
		}
		if vm.UID, err = s.freeUID(); err != nil {
			return err
		}

		temp := newMark + c.Name
		if err := os.RemoveAll(s.Dir(temp)); err != nil { // a crash may have left one
			return err
		}
		if err := os.Mkdir(s.Dir(temp), 0o700); err != nil {
			return err
		}
		if err := errors.Join(s.makeDisk(ctx, c, temp, vm.UID), s.write(vm, temp)); err != nil {
			return errors.Join(err, os.RemoveAll(s.Dir(temp)))
		}
		return os.Rename(s.Dir(temp), s.Dir(c.Name))
	})
	if err != nil {
		return spec.VM{}, err
	}
	return vm, nil
}

// freeUID is the lowest user ID that no VM has.
func (s Store) freeUID() (int, error) {
	vms, err := s.List()
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	for _, vm := range vms {
		taken[vm.UID] = true
	}
	for uid := FirstUID; uid < FirstUID+MaxVMs; uid++ {
		if !taken[uid] {
			return uid, nil
		}
	}
	return 0, fmt.Errorf("there are %d VMs, and that is the most there can be: remove one with brig rm", MaxVMs)
}

// makeDisk makes the disk of a VM. What tells this VM from others is put on it
// while it is formatted, so that the host never has to mount it.
func (s Store) makeDisk(ctx context.Context, c spec.Create, name string, uid int) error {
	seed := filepath.Join(s.Dir(name), "seed")
	defer os.RemoveAll(seed)
	id := make([]byte, 16)
	_, _ = rand.Read(id) // it never fails
	// The folders of the upper layer cover those of the image, mode and owner
	// included.
	for _, f := range []struct {
		path  string
		mode  fs.FileMode
		owner int
		text  string // of a file; folders have none
	}{
		{"", 0o755, 0, ""},
		{"work", 0o755, 0, ""},
		{"upper", 0o755, 0, ""},
		{"upper/etc", 0o755, 0, ""},
		{"upper/etc/hostname", 0o644, 0, c.Name + "\n"},
		{"upper/etc/hosts", 0o644, 0, "127.0.0.1 localhost " + c.Name + "\n"},
		{"upper/etc/resolv.conf", 0o644, 0, "nameserver " + c.DNS + "\n"},
		{"upper/etc/machine-id", 0o444, 0, hex.EncodeToString(id) + "\n"},
		{"upper/etc/ssh", 0o755, 0, ""},
		{"upper/etc/ssh/ssh_host_ed25519_key", 0o600, 0, c.HostKey},
		{"upper/home", 0o755, 0, ""},
		{"upper/home/dev", 0o700, guestUID, ""},
		{"upper/home/dev/.ssh", 0o700, guestUID, ""},
		{"upper/home/dev/.ssh/authorized_keys", 0o600, guestUID, c.AuthorizedKey + "\n"},
	} {
		path := filepath.Join(seed, f.path)
		var err error
		if f.text == "" {
			err = os.Mkdir(path, f.mode)
		} else {
			err = os.WriteFile(path, []byte(f.text), f.mode)
		}
		if err == nil {
			err = os.Chmod(path, f.mode) // whatever the umask is
		}
		if err == nil && f.owner != 0 {
			err = s.Chown(path, f.owner, f.owner)
		}
		if err != nil {
			return err
		}
	}

	path := s.Disk(name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Truncate(int64(c.DiskMiB)<<20), f.Close()); err != nil {
		return err
	}
	// A small journal that is written only when it is used keeps an empty disk at
	// 5 MB instead of 133. That is safe on a new file, which reads as zeros.
	cmd := exec.CommandContext(ctx, "mkfs.ext4", "-q", "-F", "-m", "1", "-J", "size=32",
		"-E", "lazy_journal_init=1,root_owner=0:0", "-d", seed, path)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cannot format the disk: %w: %s", err, bytes.TrimSpace(said.Bytes()))
	}
	return s.Chown(path, uid, uid)
}

func (s Store) write(vm spec.VM, name string) error {
	data, err := json.MarshalIndent(vm, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(name), record), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Sync(), f.Close()) // a power cut must not leave it empty
}

// Get reads the record of a VM and the size of its disk.
func (s Store) Get(name string) (spec.VM, error) {
	if err := vmname.Check(name); err != nil {
		return spec.VM{}, err
	}
	data, err := os.ReadFile(filepath.Join(s.Dir(name), record))
	if errors.Is(err, fs.ErrNotExist) {
		return spec.VM{}, fmt.Errorf("%s: %w", name, ErrNotFound)
	} else if err != nil {
		return spec.VM{}, err
	}
	var vm spec.VM
	if err := json.Unmarshal(data, &vm); err != nil {
		return spec.VM{}, fmt.Errorf("the record of %s is damaged, so it can only be removed: %w", name, err)
	}
	if vm.Name != name || vm.UID < FirstUID || vm.UID >= FirstUID+MaxVMs {
		return spec.VM{}, fmt.Errorf("the record of %s is damaged, so it can only be removed", name)
	}
	info, err := os.Stat(s.Disk(name))
	if err != nil {
		return vm, nil // the record alone, as while a disk is being made
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		vm.DiskUsed = st.Blocks * 512
	}
	return vm, nil
}

// List reads all VMs, sorted by name.
func (s Store) List() ([]spec.VM, error) {
	entries, err := os.ReadDir(filepath.Join(s.Root, "vms"))
	if err != nil {
		return nil, err
	}
	vms := []spec.VM{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue // being made or removed
		}
		vm, err := s.Get(e.Name())
		if err != nil {
			// Not a reason to hide the others. The disk still says which user is
			// taken.
			vm = spec.VM{Create: spec.Create{Name: e.Name()}, Damaged: true}
			if info, err := os.Stat(s.Disk(e.Name())); err == nil {
				if st, ok := info.Sys().(*syscall.Stat_t); ok {
					vm.UID, vm.DiskUsed = int(st.Uid), st.Blocks*512
				}
			}
		}
		vms = append(vms, vm)
	}
	return vms, nil
}

// Use calls f with a VM that is not changed or removed meanwhile.
func (s Store) Use(name string, f func(spec.VM) error) error {
	return s.locked(func() error {
		vm, err := s.Get(name)
		if err != nil {
			return err
		}
		return f(vm)
	})
}

// Remove deletes a VM for good. First it calls stop, if there is one, after
// which the VM must not be running. No Use comes between the two.
func (s Store) Remove(name string, stop func() error) error {
	if err := vmname.Check(name); err != nil {
		return err
	}
	return s.locked(func() error {
		if _, err := os.Lstat(s.Dir(name)); err != nil {
			return fmt.Errorf("%s: %w", name, ErrNotFound)
		}
		if stop != nil {
			if err := stop(); err != nil {
				return err
			}
		}
		// Out of the list first, so that a crash leaves no half of a VM in it.
		old := s.Dir(oldMark + name)
		if err := os.RemoveAll(old); err != nil {
			return err
		}
		if err := os.Rename(s.Dir(name), old); err != nil {
			return err
		}
		return os.RemoveAll(old)
	})
}
