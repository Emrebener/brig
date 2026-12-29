package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Emrebener/brig/internal/hostsys"
	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

const doc = `{"name":"a","vcpus":1,"memory_mib":512,"disk_mib":1024,"idle_minutes":0,"dns":"9.9.9.9",
"authorized_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJIRsj6hZBb3o6gGvT0f2mXkPSqYV1cLrVwqS9k3cQ3m",
"host_key":"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"}`

// sums of "image" and "kernel"
const (
	imageSum  = "6105d6cc76af400325e94d588ce511be5bfdbb73b437dc51eca43917d7a43e3d"
	kernelSum = "3ba7e67bf2cd8ac2d9eb5b7a40e6cba3a8d6e4a0a8d3df3ec3bb1c9b1f1ff8ee"
)

// ran is what the helper of the running test had systemd do.
var ran []string

func helper(t *testing.T) (h helperProgram, call func(stdin string, args ...string) (int, string, string)) {
	t.Helper()
	ran = nil
	h = helperProgram{
		store: store.Store{Root: t.TempDir(), Chown: func(string, int, int) error { return nil }},
		sys: hostsys.System{Root: t.TempDir(), Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return nil, nil
		}},
		getenv: func(k string) string { return map[string]string{"SUDO_UID": "1000"}[k] },
		now:    time.Now,
	}
	if err := h.store.Init(); err != nil {
		t.Fatal(err)
	}
	return h, func(stdin string, args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		h.stdin, h.stdout, h.stderr = strings.NewReader(stdin), &out, &errs
		code := h.run(t.Context(), args)
		return code, out.String(), errs.String()
	}
}

// made installs an image and a kernel, and makes the VM "a".
func made(t *testing.T, call func(string, ...string) (int, string, string)) (int, string, string) {
	t.Helper()
	for _, kind := range []string{"image", "kernel"} {
		sum := sha256.Sum256([]byte(kind))
		if code, _, errs := call(kind, "install", kind, hex.EncodeToString(sum[:])); code != 0 {
			t.Fatal(errs)
		}
	}
	return call(doc, "create")
}

func TestAVMFromCreateToRemove(t *testing.T) {
	_, call := helper(t)
	code, out, errs := made(t, call)
	var vm spec.VM
	if err := json.Unmarshal([]byte(out), &vm); code != 0 || err != nil || vm.Name != "a" || vm.UID != store.FirstUID {
		t.Fatalf("create: %d, %q, %q, %v", code, out, errs, err)
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Error("create gives the private key back")
	}
	var list []spec.VM
	_, out, _ = call("", "list")
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].Name != "a" || list[0].DiskUsed == 0 {
		t.Errorf("list: %q, %v", out, err)
	}
	ran = nil
	for _, verb := range []string{"start", "stop", "remove"} {
		if code, out, errs := call("", verb, "a"); code != 0 || out != "" {
			t.Errorf("%s: %q, %q", verb, out, errs)
		}
	}
	want := []string{
		"systemctl set-property --runtime brig-vm@a.service MemoryMax=640M MemorySwapMax=640M CPUQuota=100%", "systemctl start brig-vm@a.service",
		"systemctl stop brig-vm@a.service brig-net@a.service",
		"systemctl stop brig-vm@a.service brig-net@a.service", "systemctl revert brig-vm@a.service",
	}
	if !slices.Equal(ran, want) {
		t.Errorf("start, stop and remove ran\n%s", strings.Join(ran, "\n"))
	}
	if _, out, _ := call("", "list"); strings.TrimSpace(out) != "[]" {
		t.Errorf("an empty list is %q", out)
	}
}

// After a power cut a jail is left, and in it a link to the disk. The disk is
// gone only when both are.
func TestRemoveAlsoDeletesAJailThatACrashLeft(t *testing.T) {
	h, call := helper(t)
	made(t, call)
	vm, err := h.store.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if err := jail.Prepare(h.store, vm); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := call("", "remove", "a"); code != 0 {
		t.Fatal(errs)
	}
	_ = filepath.WalkDir(h.store.Root, func(path string, d os.DirEntry, _ error) error {
		if strings.HasSuffix(path, ".ext4") {
			t.Errorf("the disk is still at %s", path)
		}
		return nil
	})
}

// A start that comes between the stop and the removal would boot a VM that
// then has no record, and whose user the next VM gets too.
func TestNothingStartsWhileAVMIsRemoved(t *testing.T) {
	h, call := helper(t)
	made(t, call)
	var started, removing atomic.Bool
	result := make(chan int, 1)
	h.sys.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch args[0] {
		case "stop":
			removing.Store(true)
			go func() {
				other := h
				other.stdout, other.stderr = io.Discard, io.Discard
				result <- other.run(context.Background(), []string{"start", "a"})
			}()
			time.Sleep(200 * time.Millisecond)
		case "start":
			started.Store(true)
		}
		return nil, nil
	}
	h.stdout, h.stderr = io.Discard, io.Discard
	if code := h.run(t.Context(), []string{"remove", "a"}); code != 0 || !removing.Load() {
		t.Fatalf("remove: %d", code)
	}
	if code := <-result; code != 1 || started.Load() {
		t.Errorf("the start gives %d, and systemd was asked to start: %v", code, started.Load())
	}
}

func TestMistakesAreOneLineAndExitCode1(t *testing.T) {
	_, call := helper(t)
	for _, args := range [][]string{
		{}, {"nope"}, {"--help"}, {"list", "a"}, {"remove"}, {"remove", "a", "b"}, {"remove", "nobody"}, {"install", "image"},
		{"install", "disk", imageSum}, {"install", "image", kernelSum}, {"create", "a"}, {"create"}, {"start", "nobody"}, {"stop", "nobody"}, {"connect", "nobody"}, {"setup"},
	} {
		code, out, errs := call("", args...)
		if code != 1 || out != "" || strings.Count(errs, "\n") != 1 || !strings.HasSuffix(errs, "\n") {
			t.Errorf("%v: %d, %q, %q", args, code, out, errs)
		}
	}
}

// ssh gives its proxy command a socket as standard output, and gets the
// connection through it.
func TestConnectHandsOverTheConnection(t *testing.T) {
	h, _ := helper(t)
	run := filepath.Join(h.store.Root, "jail/firecracker/a/root/run")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	// The path of a socket cannot be long, so listen at it from nearby.
	t.Chdir(run)
	l, err := net.Listen("unix", "v.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		line := make([]byte, len("CONNECT 22\n"))
		_, _ = io.ReadFull(c, line)
		_, _ = c.Write([]byte("OK 1073741824\nSSH-2.0-guest\r\n"))
		c.Close()
	}()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	h.stdoutFD = pair[1]
	var errs bytes.Buffer
	h.stderr = &errs
	if code := h.run(t.Context(), []string{"connect", "a"}); code != 0 {
		t.Fatal(errs.String())
	}
	unix.Close(pair[1])
	data, control := make([]byte, 1), make([]byte, unix.CmsgSpace(4))
	n, cn, _, _, err := unix.Recvmsg(pair[0], data, control, 0)
	if err != nil || n != 1 {
		t.Fatalf("%d bytes, %v", n, err)
	}
	messages, err := unix.ParseSocketControlMessage(control[:cn])
	if err != nil || len(messages) != 1 {
		t.Fatalf("%v, %v", messages, err)
	}
	fds, err := unix.ParseUnixRights(&messages[0])
	if err != nil || len(fds) != 1 {
		t.Fatalf("%v, %v", fds, err)
	}
	f := os.NewFile(uintptr(fds[0]), "guest")
	defer f.Close()
	if got, _ := io.ReadAll(f); string(got) != "SSH-2.0-guest\r\n" {
		t.Errorf("through the connection comes %q", got)
	}
}

// Firecracker answers, and ends when the guest has shut down. Its connection
// ends with it.
func TestShutdownWaitsForTheEnd(t *testing.T) {
	h, _ := helper(t)
	h.getenv = func(string) string { return "" }
	h.stderr = io.Discard
	if code := h.run(t.Context(), []string{"shutdown", "a"}); code != 0 {
		t.Error("a VM that has ended by itself cannot be shut down")
	}
	run := filepath.Join(h.store.Root, "jail/firecracker/a/root/run")
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(run)
	l, err := net.Listen("unix", "api.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	asked := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			asked <- err.Error()
			return
		}
		body, _ := io.ReadAll(r.Body)
		asked <- r.Method + " " + r.URL.Path + " " + string(body)
		_, _ = c.Write([]byte("HTTP/1.1 204 \r\nServer: Firecracker API\r\nConnection: keep-alive\r\n\r\n"))
		time.Sleep(300 * time.Millisecond)
	}()
	start := time.Now()
	if code := h.run(t.Context(), []string{"shutdown", "a"}); code != 0 {
		t.Error("shutdown fails")
	}
	if took := time.Since(start); took < 250*time.Millisecond || took > 3*time.Second {
		t.Errorf("it came back after %v, and Firecracker ended after 300ms", took)
	}
	if got := <-asked; got != `PUT /actions {"action_type":"SendCtrlAltDel"}` {
		t.Errorf("Firecracker was asked %q", got)
	}
}

func TestABadNameGoesNowhere(t *testing.T) {
	h, _ := helper(t)
	// A store that cannot even be opened shows whether it was touched.
	if err := os.RemoveAll(h.store.Root); err != nil {
		t.Fatal(err)
	}
	for name, v := range verbs {
		if v.words != oneVM {
			continue
		}
		h.getenv = func(k string) string {
			if k == "SUDO_UID" && !v.internal {
				return "1000"
			}
			return ""
		}
		for _, bad := range []string{"../a", "a/b", "", "-a", "A", "a\nb", "a b", "a%n", strings.Repeat("a", 33)} {
			var errs bytes.Buffer
			h.stderr = &errs
			if code := h.run(t.Context(), []string{name, bad}); code != 1 || !strings.Contains(errs.String(), "cannot be a name") {
				t.Errorf("%s %q: %d, %q", name, bad, code, errs.String())
			}
		}
	}
	if len(ran) > 0 {
		t.Errorf("systemd was asked for %v", ran)
	}
}

func TestSystemdsVerbsAreNotForSudo(t *testing.T) {
	_, call := helper(t)
	var internal []string
	for name, v := range verbs {
		if v.internal {
			internal = append(internal, name)
			if code, _, errs := call("", name, "a"); code != 1 || !strings.Contains(errs, "only systemd") {
				t.Errorf("%s: %d, %q", name, code, errs)
			}
		}
	}
	slices.Sort(internal)
	if want := []string{"clean", "net-down", "net-up", "run", "shutdown"}; !slices.Equal(internal, want) {
		t.Errorf("systemd's verbs are %v, want %v", internal, want)
	}
}

// The helper runs as root. What it is made of stays small enough to read.
func TestTheHelperDependsOnLittle(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{
		"github.com/Emrebener/brig/cmd/brig-helper", "github.com/Emrebener/brig/internal/fcconf", "github.com/Emrebener/brig/internal/hostsys",
		"github.com/Emrebener/brig/internal/jail", "github.com/Emrebener/brig/internal/netrules", "github.com/Emrebener/brig/internal/spec",
		"github.com/Emrebener/brig/internal/store", "github.com/Emrebener/brig/internal/vmname", "golang.org/x/sys/unix",
	}
	for _, p := range strings.Fields(string(out)) {
		if !slices.Contains(allowed, p) {
			t.Errorf("the helper depends on %s", p)
		}
	}
}
