package jail

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Emrebener/brig/internal/fcconf"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

// newVM is a store with one VM in it. What changes hands is noted by the path
// inside the jail.
func newVM(t *testing.T) (store.Store, spec.VM, map[string]int) {
	t.Helper()
	owners := map[string]int{}
	// Unix sockets need a short path.
	root, err := os.MkdirTemp("", "brig")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := store.Store{Root: root, Chown: func(path string, uid, _ int) error {
		if _, place, ok := strings.Cut(path, "/root/"); ok {
			owners[place] = uid
		}
		return nil
	}}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	for _, k := range []store.Kind{store.Image, store.Kernel} {
		sum := sha256.Sum256([]byte(k))
		if err := s.Install(k, hex.EncodeToString(sum[:]), strings.NewReader(string(k)), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	vm, err := s.Create(context.Background(), spec.Create{
		Name: "a", VCPUs: 2, MemoryMiB: 512, DiskMiB: 1024, IdleMinutes: 5, DNS: "9.9.9.9", AuthorizedKey: "k", HostKey: "h",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s, vm, owners
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}

func TestAJailHoldsWhatItsVMNeedsAndNoMore(t *testing.T) {
	s, vm, owners := newVM(t)
	if err := Prepare(s, vm); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(s.Root, "jail/firecracker/a/root")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{fcconf.Base, "config.json", fcconf.Disk, "run", fcconf.Kernel}; !slices.Equal(names, want) {
		t.Errorf("the jail holds %v, want %v", names, want)
	}
	image, _ := s.Path(store.Image, vm.Image)
	kernel, _ := s.Path(store.Kernel, vm.Kernel)
	for inside, outside := range map[string]string{fcconf.Base: image, fcconf.Kernel: kernel, fcconf.Disk: s.Disk("a")} {
		if inode(t, filepath.Join(root, inside)) != inode(t, outside) {
			t.Errorf("%s is a copy", inside)
		}
	}
	want, _ := fcconf.Config(2, 512, 5)
	if got, _ := os.ReadFile(filepath.Join(root, "config.json")); string(got) != string(want) {
		t.Errorf("the config is %s", got)
	}
	// Only the folder for its sockets is new and its own.
	if len(owners) != 1 || owners["run"] != vm.UID {
		t.Errorf("given to the VM's user: %v", owners)
	}
	if info, _ := os.Stat(filepath.Join(root, "run")); info.Mode().Perm() != 0o700 {
		t.Errorf("run has mode %v", info.Mode())
	}
}

func TestAStaleJailIsReplaced(t *testing.T) {
	s, vm, _ := newVM(t)
	root := filepath.Join(s.Root, "jail/firecracker/a/root")
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"evil", "run/v.sock", fcconf.Kernel} {
		if err := os.WriteFile(filepath.Join(root, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Prepare(s, vm); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"evil", "run/v.sock"} {
		if _, err := os.Lstat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s is still there", f)
		}
	}
	if err := Clean(s, "a"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.Root, "jail/firecracker")); len(entries) != 0 {
		t.Errorf("after Clean there is %v", entries)
	}
	if _, err := os.Stat(s.Disk("a")); err != nil {
		t.Errorf("Clean deleted the disk itself: %v", err)
	}
	if err := Clean(s, "a"); err != nil {
		t.Errorf("Clean fails when there is nothing: %v", err)
	}
}

func TestTheJailersArguments(t *testing.T) {
	s := store.Store{Root: "/var/lib/brig"}
	path, argv := Command(s, spec.VM{Create: spec.Create{Name: "a"}, UID: 870003})
	want := "/var/lib/brig/firecracker/1.19.0/jailer --id a --exec-file /var/lib/brig/firecracker/1.19.0/firecracker" +
		" --uid 870003 --gid 870003 --cgroup-version 2 --chroot-base-dir /var/lib/brig/jail --netns /run/brig/a/netns" +
		" --resource-limit no-file=1024 -- --config-file /config.json --api-sock /run/api.sock"
	if got := strings.Join(argv, " "); got != want || path != argv[0] {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// serve listens at path and answers each connection with f.
func serve(t *testing.T, path string, f func(net.Conn)) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); f(c) }()
		}
	}()
}

func TestDialReachesTheJailsOwnSocket(t *testing.T) {
	s, vm, _ := newVM(t)
	if err := Prepare(s, vm); err != nil {
		t.Fatal(err)
	}
	serve(t, filepath.Join(s.Root, "jail/firecracker/a/root/run/v.sock"), func(c net.Conn) { _, _ = c.Write([]byte("mine")) })
	c, err := Dial(s, "a", fcconf.VSock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got, _ := io.ReadAll(c); string(got) != "mine" {
		t.Errorf("got %q", got)
	}
}

// Whoever breaks out of the VM owns the jail's folder, and could put a link to
// one of the host's sockets where root expects the VM's.
func TestDialIsNotLedOutOfTheJail(t *testing.T) {
	s, vm, _ := newVM(t)
	outside := filepath.Join(s.Root, "host")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	serve(t, filepath.Join(outside, "v.sock"), func(c net.Conn) { _, _ = c.Write([]byte("the host's")) })
	run := filepath.Join(s.Root, "jail/firecracker/a/root/run")
	for what, prepare := range map[string]func() error{
		"the socket is a link": func() error { return os.Symlink(filepath.Join(outside, "v.sock"), filepath.Join(run, "v.sock")) },
		"its folder is a link": func() error { _ = os.Remove(run); return os.Symlink(outside, run) },
		"a relative link":      func() error { return os.Symlink("../../../../../host/v.sock", filepath.Join(run, "v.sock")) },
		"a file":               func() error { return os.WriteFile(filepath.Join(run, "v.sock"), nil, 0o600) },
		"nothing":              func() error { return nil },
	} {
		if err := Prepare(s, vm); err != nil {
			t.Fatal(err)
		}
		if err := prepare(); err != nil {
			t.Fatal(err)
		}
		if c, err := Dial(s, "a", fcconf.VSock); err == nil {
			got, _ := io.ReadAll(c)
			c.Close()
			t.Errorf("%s: Dial connects and reads %q", what, got)
		}
	}
}

func TestTheHandshakeWithFirecracker(t *testing.T) {
	patience = 200 * time.Millisecond
	t.Cleanup(func() { patience = 5 * time.Second })
	for what, tc := range map[string]struct {
		answer string
		ok     bool
	}{
		"as documented":     {"OK 1073741824\n", true},
		"with more after":   {"OK 1073741824\nSSH-2.0-x\r\n", true},
		"an error":          {"NO\n", false},
		"no number":         {"OK \n", false},
		"a strange number":  {"OK 12x\n", false},
		"an endless line":   {"OK " + strings.Repeat("1", 1000), false},
		"closed at once":    {"", false},
		"silence":           {"wait", false},
		"silence in a line": {"OK 1wait", false},
	} {
		here, there := net.Pipe()
		go func() {
			line, _ := bufio.NewReader(there).ReadString('\n')
			if line != "CONNECT 22\n" {
				t.Errorf("Firecracker is asked %q", line)
			}
			text, wait := strings.CutSuffix(tc.answer, "wait")
			_, _ = there.Write([]byte(text))
			if !wait {
				there.Close()
			}
		}()
		start := time.Now()
		err := Handshake(here, 22)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", what, err)
		}
		if time.Since(start) > time.Second {
			t.Errorf("%s: it took %v", what, time.Since(start))
		}
		if what == "with more after" {
			if rest, _ := io.ReadAll(here); string(rest) != "SSH-2.0-x\r\n" {
				t.Errorf("%q is left for ssh", rest)
			}
		}
		here.Close()
		there.Close()
	}
}
