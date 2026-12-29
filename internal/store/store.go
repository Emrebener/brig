// Package store is the folder in which brig-helper keeps everything: images,
// kernels, and a record and a disk for each VM. It belongs to root.
//
// It never mounts, checks or repairs a VM's disk. The guest decides what is on
// it, and the host's kernel should not have to read that.
package store

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Default is where the store is on a real system.
const Default = "/var/lib/brig"

var (
	ErrNotFound = errors.New("there is no such VM")
	ErrExists   = errors.New("there is already a VM with that name")
	ErrNotBuilt = errors.New("nothing has been built yet: run brig build")
)

// Store is a store. Everything in it belongs to root but the VMs' disks, each
// of which belongs to the user of its VM.
type Store struct {
	Root  string
	Chown func(path string, uid, gid int) error
}

// Init makes the folders of the store.
func (s Store) Init() error {
	for _, dir := range []string{"", "image", "kernel", "vms", "jail"} {
		if err := os.MkdirAll(filepath.Join(s.Root, dir), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// locked runs f while no other process changes the store.
func (s Store) locked(f func() error) error {
	lock, err := os.OpenFile(filepath.Join(s.Root, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // and with it the lock
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	return f()
}
