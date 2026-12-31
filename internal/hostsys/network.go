package hostsys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/netrules"
	"github.com/Emrebener/brig/internal/spec"
)

// NetUp makes the namespace that pasta has made, below the process pasta, into
// the network of a VM: with the firewall rules, and then with the device that
// the guest is connected to. In this order the guest never has a network
// without rules.
func (sys System) NetUp(ctx context.Context, vm spec.VM, pasta int) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pid, err := namespaceBelow(ctx, pasta)
	if err != nil {
		return err
	}
	nets, err := hostNets()
	if err != nil {
		return err
	}
	// From here on it is this namespace, whatever becomes of the process.
	ns, err := os.Open(filepath.Join("/proc", pid, "ns/net"))
	if err != nil {
		return err
	}
	defer ns.Close()
	at := jail.NetNS(vm.Name)
	if err := inMountsOf(computer, func() error { return errors.Join(dropNamespace(at), nameNamespace(ns, at)) }); err != nil {
		return fmt.Errorf("cannot name the network namespace: %w", err)
	}

	return inNamespace(ns, func() error {
		if err := waitForLink(ctx, netrules.UpName); err != nil {
			return err
		}
		for path, value := range netrules.Sysctls {
			if err := os.WriteFile("/proc/sys/"+path, []byte(value), 0); err != nil {
				return err
			}
		}
		rules := exec.CommandContext(ctx, "nft", "-f", "-")
		rules.Stdin = strings.NewReader(netrules.Ruleset(nets))
		if out, err := rules.CombinedOutput(); err != nil {
			return fmt.Errorf("nft refuses the rules: %w: %s", err, bytes.TrimSpace(out))
		}
		id := strconv.Itoa(vm.UID)
		for _, args := range [][]string{
			{"link", "set", "lo", "up"},
			{"tuntap", "add", netrules.TapName, "mode", "tap", "user", id, "group", id},
			{"addr", "add", netrules.TapAddr, "dev", netrules.TapName},
			{"link", "set", netrules.TapName, "up"},
		} {
			if out, err := exec.CommandContext(ctx, "ip", args...).CombinedOutput(); err != nil {
				return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
			}
		}
		return nil
	})
}

// NetDown removes the name of a VM's namespace. The namespace itself ends with
// the last process in it.
func NetDown(name string) error {
	return inMountsOf(computer, func() error { return dropNamespace(jail.NetNS(name)) })
}

// nameNamespace gives a network namespace a path, by which the jailer can join
// it.
func nameNamespace(ns *os.File, at string) error {
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, nil, 0o600)); err != nil {
		return err
	}
	return unix.Mount(fmt.Sprintf("/proc/self/fd/%d", ns.Fd()), at, "", unix.MS_BIND, "")
}

// dropNamespace takes the path away again, with its folder, if it is there.
func dropNamespace(at string) error {
	if err := unix.Unmount(at, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
		return err // EINVAL: it is no mount
	}
	return os.RemoveAll(filepath.Dir(at))
}

// computer is what the computer's own processes see mounted. systemd gives
// each command of brig-net@.service a view of its own, in which a mount would
// be seen by nobody else.
var computer = "/proc/1/ns/mnt" // only tests change it

// inMountsOf runs f with the view of the file system at path.
func inMountsOf(path string, f func() error) error {
	return onOwnThread(func() error {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		// Threads of a process share their root folder, and none of those can
		// change the view alone.
		if err := unix.Unshare(unix.CLONE_FS); err != nil {
			return err
		}
		if err := unix.Setns(fd, unix.CLONE_NEWNS); err != nil {
			return fmt.Errorf("cannot enter the mount namespace: %w", err)
		}
		return f()
	})
}

// namespaceBelow finds a process below pid that has a network namespace of its
// own. It waits for one, as pasta needs a moment.
func namespaceBelow(ctx context.Context, pid int) (string, error) {
	own, err := os.Readlink("/proc/thread-self/ns/net")
	if err != nil {
		return "", err
	}
	for {
		for queue := []string{strconv.Itoa(pid)}; len(queue) > 0; queue = queue[1:] {
			dir := filepath.Join("/proc", queue[0])
			if ns, err := os.Readlink(filepath.Join(dir, "ns/net")); err == nil && ns != own {
				return queue[0], nil
			}
			children, _ := os.ReadFile(filepath.Join(dir, "task", queue[0], "children"))
			queue = append(queue, strings.Fields(string(children))...)
		}
		if err := pause(ctx); err != nil {
			return "", errors.New("pasta has made no network namespace")
		}
	}
}

func waitForLink(ctx context.Context, name string) error {
	for {
		if link, err := net.InterfaceByName(name); err == nil && link.Flags&net.FlagUp != 0 {
			if addrs, err := link.Addrs(); err == nil && len(addrs) > 0 {
				return nil
			}
		}
		if err := pause(ctx); err != nil {
			return fmt.Errorf("pasta has not made the device %s", name)
		}
	}
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Millisecond):
		return nil
	}
}

// inNamespace runs f in a network namespace, commands that it starts included.
// It refuses this computer's own, in which the rules would cut off the computer
// itself.
func inNamespace(ns *os.File, f func() error) error {
	own, err := os.Readlink("/proc/thread-self/ns/net")
	if err != nil {
		return err
	}
	return onOwnThread(func() error {
		if err := unix.Setns(int(ns.Fd()), unix.CLONE_NEWNET); err != nil {
			return fmt.Errorf("cannot enter the network namespace: %w", err)
		}
		if now, err := os.Readlink("/proc/thread-self/ns/net"); err != nil || now == own {
			return errors.New("the network namespace of the VM is that of this computer")
		}
		return f()
	})
}

// onOwnThread runs f on a thread that nothing else ever uses: it is not
// unlocked, so it ends with its goroutine. It can be the first thread of the
// process, which is the one that /proc/self shows, so look at
// /proc/thread-self.
func onOwnThread(f func() error) error {
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		result <- f()
	}()
	return <-result
}

// hostNets are the networks that this computer is in now.
func hostNets() (list []netip.Prefix, err error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			list = append(list, p)
		}
	}
	return list, nil
}
