package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Kind is a kind of file that VMs share. Each is named after its SHA-256.
type Kind string

const (
	Image  Kind = "image"
	Kernel Kind = "kernel"
)

// maxFile is far above the size of any image, and far below that of a disk.
const maxFile = 16 << 30

var checksum = regexp.MustCompile(`\A[0-9a-f]{64}\z`)

// Path is where the file with that checksum is.
func (s Store) Path(k Kind, sha string) (string, error) {
	if k != Image && k != Kernel {
		return "", fmt.Errorf("%q is neither an image nor a kernel", string(k))
	}
	if !checksum.MatchString(sha) {
		return "", fmt.Errorf("%q is not a SHA-256 checksum", sha)
	}
	path := filepath.Join(s.Root, string(k), sha)
	_, err := os.Stat(path)
	return path, err
}

// Install stores what r gives, if it has that checksum. It is then the newest
// of its kind, which new VMs use.
func (s Store) Install(k Kind, sha string, r io.Reader, now time.Time) error {
	path, err := s.Path(k, sha)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), newMark)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // after the rename there is none
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(r, maxFile+1))
	if err != nil {
		return err
	}
	if n > maxFile {
		return fmt.Errorf("the %s is over %d GB", k, maxFile>>30)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != sha {
		return fmt.Errorf("the %s has the checksum %s, not %s", k, got, sha)
	}
	if err := errors.Join(f.Chmod(0o444), f.Sync(), os.Chtimes(f.Name(), now, now)); err != nil {
		return err
	}
	return s.locked(func() error { return os.Rename(f.Name(), path) })
}

// Newest is the checksum of the file of that kind that was installed last.
func (s Store) Newest(k Kind) (string, error) {
	entries, err := os.ReadDir(filepath.Join(s.Root, string(k)))
	if err != nil {
		return "", err
	}
	var newest string
	var at time.Time
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !checksum.MatchString(e.Name()) {
			continue
		}
		if newest == "" || info.ModTime().After(at) {
			newest, at = e.Name(), info.ModTime()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no %s: %w", k, ErrNotBuilt)
	}
	return newest, nil
}

// Collect deletes the images and kernels that no VM uses, but never the newest,
// and returns their checksums. It also deletes what was interrupted.
func (s Store) Collect() (removed []string, err error) {
	err = s.locked(func() error {
		vms, err := s.List()
		if err != nil {
			return err
		}
		used := map[string]bool{}
		for _, vm := range vms {
			used[vm.Image], used[vm.Kernel] = true, true
		}
		if err := s.sweep(); err != nil {
			return err
		}
		for _, k := range []Kind{Image, Kernel} {
			newest, err := s.Newest(k)
			if errors.Is(err, ErrNotBuilt) {
				continue
			} else if err != nil {
				return err
			}
			entries, err := os.ReadDir(filepath.Join(s.Root, string(k)))
			if err != nil {
				return err
			}
			for _, e := range entries {
				sha := e.Name()
				if !checksum.MatchString(sha) || sha == newest || used[sha] {
					continue
				}
				if err := os.Remove(filepath.Join(s.Root, string(k), sha)); err != nil {
					return err
				}
				removed = append(removed, sha)
			}
		}
		return nil
	})
	return removed, err
}

// sweep deletes what an interrupted create, remove or install left. The store
// is locked, so no VM is being made or removed now, but a file may be coming in.
func (s Store) sweep() error {
	for _, mark := range []string{newMark, oldMark} {
		left, err := filepath.Glob(filepath.Join(s.Root, "vms", mark+"*"))
		if err != nil {
			return err
		}
		for _, path := range left {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
	}
	for _, k := range []Kind{Image, Kernel} {
		left, err := filepath.Glob(filepath.Join(s.Root, string(k), newMark+"*"))
		if err != nil {
			return err
		}
		for _, path := range left {
			if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
