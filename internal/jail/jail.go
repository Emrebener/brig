// Package jail makes the folder that Firecracker is locked into, and reaches
// into it from outside.
//
// Firecracker's jailer does the locking: it makes that folder the process's
// root folder, joins the VM's network namespace, and becomes the VM's user. The
// user owns the folder. So if a guest breaks out into Firecracker, everything in
// the jail is the attacker's, and whatever root does there must expect that.
package jail

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Emrebener/brig/internal/fcconf"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

// Version is the Firecracker release that brig runs.
const Version = "1.19.0"

const configFile = "config.json"

// Binaries is the folder with Firecracker and its jailer.
func Binaries(s store.Store) string { return filepath.Join(s.Root, "firecracker", Version) }

// RunDir is a folder for what only exists while the VM runs, and NetNS its
// network namespace.
func RunDir(name string) string { return filepath.Join("/run/brig", name) }
func NetNS(name string) string  { return filepath.Join(RunDir(name), "netns") }

// The jailer makes this path out of the name of the program and the --id.
func folder(s store.Store, name string) string {
	return filepath.Join(s.Root, "jail", "firecracker", name)
}

func root(s store.Store, name string) string { return filepath.Join(folder(s, name), "root") }

// Prepare makes the jail of a VM, in place of any that a crash left.
func Prepare(s store.Store, vm spec.VM) error {
	if err := Clean(s, vm.Name); err != nil {
		return err
	}
	image, err := s.Path(store.Image, vm.Image)
	if err != nil {
		return fmt.Errorf("the image of %s is missing: %w", vm.Name, err)
	}
	kernel, err := s.Path(store.Kernel, vm.Kernel)
	if err != nil {
		return fmt.Errorf("the kernel of %s is missing: %w", vm.Name, err)
	}
	config, err := fcconf.Config(vm.VCPUs, vm.MemoryMiB, vm.IdleMinutes)
	if err != nil {
		return err
	}
	root := root(s, vm.Name)
	run := filepath.Join(root, "run")
	return errors.Join(
		os.MkdirAll(run, 0o700),
		// Links, not copies: they take no space, and what the guest writes to its
		// disk is on the real one. The image and the kernel belong to root and
		// nobody may write to them.
		os.Link(image, filepath.Join(root, fcconf.Base)),
		os.Link(kernel, filepath.Join(root, fcconf.Kernel)),
		os.Link(s.Disk(vm.Name), filepath.Join(root, fcconf.Disk)),
		os.WriteFile(filepath.Join(root, configFile), config, 0o444),
		os.Chmod(filepath.Join(root, configFile), 0o444), // whatever the umask is
		s.Chown(run, vm.UID, vm.UID),
	)
}

// Clean deletes the jail of a VM, if there is one. The VM must not be running.
func Clean(s store.Store, name string) error {
	return os.RemoveAll(folder(s, name))
}

// Command is the jailer's command line for a VM. The jailer turns into
// Firecracker once everything is locked.
func Command(s store.Store, vm spec.VM) (path string, argv []string) {
	id := strconv.Itoa(vm.UID)
	path = filepath.Join(Binaries(s), "jailer")
	return path, []string{
		path, "--id", vm.Name, "--exec-file", filepath.Join(Binaries(s), "firecracker"),
		"--uid", id, "--gid", id,
		"--cgroup-version", "2", // systemd sets the limits, so none are given here
		"--chroot-base-dir", filepath.Join(s.Root, "jail"),
		"--netns", NetNS(vm.Name),
		"--resource-limit", "no-file=1024",
		"--", "--config-file", "/" + configFile, "--api-sock", "/" + fcconf.APISock,
	}
}

// Dial connects to a socket in the jail. The kernel follows no link on the way,
// so the jail's owner cannot lead root to a socket of the host.
func Dial(s store.Store, name, sock string) (*net.UnixConn, error) {
	dir, err := os.OpenFile(root(s, name), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat2(int(dir.Fd()), sock, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot open %s in the jail of %s: %w", sock, name, err)
	}
	defer unix.Close(fd)
	// This path leads to what was just opened, whatever is there by now.
	c, err := net.DialTimeout("unix", fmt.Sprintf("/proc/self/fd/%d", fd), patience)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to %s in the jail of %s: %w", sock, name, err)
	}
	return c.(*net.UnixConn), nil
}

// patience is how long Firecracker may take to answer.
var patience = 5 * time.Second

var accepted = regexp.MustCompile(`\AOK [0-9]+\n\z`)

// Handshake asks Firecracker to connect c to a vsock port of the guest. From
// then on c is that connection.
func Handshake(c net.Conn, port int) error {
	if err := c.SetDeadline(time.Now().Add(patience)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(c, "CONNECT %d\n", port); err != nil {
		return err
	}
	// One byte at a time: what comes after the line is not for us.
	var line []byte
	for b := make([]byte, 1); len(line) < 32 && (len(line) == 0 || line[len(line)-1] != '\n'); {
		if _, err := c.Read(b); err != nil {
			return fmt.Errorf("the guest does not answer on port %d: %w", port, err)
		}
		line = append(line, b[0])
	}
	if !accepted.Match(line) {
		return fmt.Errorf("Firecracker answers %q", line)
	}
	return c.SetDeadline(time.Time{})
}

// Shutdown asks the guest to shut down, and returns when Firecracker has ended
// or the time is up. It is no error if the VM has ended by itself.
func Shutdown(s store.Store, name string, limit time.Duration) error {
	c, err := Dial(s, name, fcconf.APISock)
	if err != nil {
		return nil
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(limit)); err != nil {
		return err
	}
	const body = `{"action_type":"SendCtrlAltDel"}`
	if _, err := fmt.Fprintf(c, "PUT /actions HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
		len(body), body); err != nil {
		return err
	}
	// Whatever the answer is: the connection ends when Firecracker does.
	_, err = io.Copy(io.Discard, c)
	return err
}
