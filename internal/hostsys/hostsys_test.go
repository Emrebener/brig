package hostsys

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/netrules"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

// calls is a Runner that notes the commands and answers some of them.
type calls struct {
	list    []string
	answers map[string]string // by the start of the command
	fail    string            // a command that starts like this fails
}

func (c *calls) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	c.list = append(c.list, line)
	if c.fail != "" && strings.HasPrefix(line, c.fail) {
		return []byte("it says why"), errors.New("exit status 1")
	}
	for start, answer := range c.answers {
		if strings.HasPrefix(line, start) {
			return []byte(answer), nil
		}
	}
	return nil, nil
}

func need(t *testing.T, tool string) {
	t.Helper()
	if _, err := exec.LookPath(tool); err != nil {
		t.Skipf("%s is not installed", tool)
	}
}

func TestSystemdAcceptsTheUnits(t *testing.T) {
	need(t, "systemd-analyze")
	// An older systemd does not know all settings, and brig needs one that does.
	out, _ := exec.Command("systemd-analyze", "--version").Output()
	if f := strings.Fields(string(out)); len(f) < 2 || f[1] < "257" {
		t.Skipf("systemd 257 or newer is needed, and this is %.20q", out)
	}
	dir := t.TempDir()
	for _, f := range []string{"brig-net", "brig-vm"} {
		data, err := files.ReadFile("files/" + f + "@.service")
		if err != nil {
			t.Fatal(err)
		}
		// Neither the helper nor its user has to be on the computer that tests.
		text := strings.ReplaceAll(string(data), HelperPath, "/usr/bin/true")
		text = strings.ReplaceAll(text, "/usr/bin/pasta", "/usr/bin/true")
		text = strings.ReplaceAll(text, "User=brig-net", "User=daemon")
		if err := os.WriteFile(filepath.Join(dir, f+"@a.service"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("systemd-analyze", "verify", "--man=no", "--recursive-errors=no",
		filepath.Join(dir, "brig-vm@a.service"), filepath.Join(dir, "brig-net@a.service")).CombinedOutput()
	if err != nil || len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestPastaMakesTheNetworkThatTheRulesAreFor(t *testing.T) {
	unit, err := files.ReadFile("files/brig-net@.service")
	if err != nil {
		t.Fatal(err)
	}
	addr, bits, _ := strings.Cut(netrules.UpAddr, "/")
	for _, want := range []string{
		"--ns-ifname " + netrules.UpName + " ", "--address " + addr + " ", "--netmask " + bits + " ", "--gateway " + netrules.UpGateway + " ",
		"--no-map-gw ", "--map-host-loopback none ", "--map-guest-addr none ",
		"--tcp-ports none ", "--udp-ports none ", "--tcp-ns none ", "--udp-ns none ", "--ipv4-only ",
	} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("pasta runs without %q", want)
		}
	}
}

// If the program that carries a VM's traffic is taken over, systemd still keeps
// it from what the rules in the namespace refuse.
func TestPastaItselfCannotReachWhatIsRefused(t *testing.T) {
	unit, _ := files.ReadFile("files/brig-net@.service")
	var denied []string
	for line := range strings.Lines(string(unit)) {
		if list, ok := strings.CutPrefix(line, "IPAddressDeny="); ok {
			denied = append(denied, strings.Fields(list)...)
		}
	}
	for _, p := range netrules.Blocked {
		if !slices.Contains(denied, p.String()) {
			t.Errorf("%s is not denied", p)
		}
	}
	if !slices.Contains(denied, "::/0") {
		t.Error("IPv6 is not denied")
	}
}

// systemd gives every command of brig-net@.service a view of the file system of
// its own, those with a "+" too, because the unit has PrivateTmp and the like.
// A mount made in there is seen by nobody else, least of all by a VM.
func TestANamespaceIsNamedWhereVMsSeeIt(t *testing.T) {
	const role = "BRIG_TEST_ROLE"
	mounted := func(at string) bool {
		data, _ := os.ReadFile("/proc/self/mountinfo")
		return strings.Contains(string(data), " "+at+" ")
	}
	again := func(as string, with ...string) *exec.Cmd {
		cmd := exec.Command("unshare", append(with, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")...)
		cmd.Env = append(os.Environ(), role+"="+as)
		return cmd
	}
	switch os.Getenv(role) {
	case "": // an ordinary user
		if err := exec.Command("unshare", "-rmn", "true").Run(); err != nil {
			t.Skip("this system does not let users make namespaces")
		}
		if out, err := again("computer", "--map-root-user", "--mount", "--net", "--propagation", "shared").CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
	case "computer": // stands for the computer
		dir := t.TempDir()
		cmd := again("unit", "--mount", "--propagation", "slave")
		cmd.Env = append(cmd.Env, "DIR="+dir, fmt.Sprintf("HOST=/proc/%d/ns/mnt", os.Getpid()))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if mounted(dir + "/plain/netns") {
			t.Error("a mount made in the unit is seen outside, so this test shows nothing")
		}
		if !mounted(dir + "/named/netns") {
			t.Error("the namespace is not named outside of the unit")
		}
		if err := dropNamespace(dir + "/named/netns"); err != nil {
			t.Error(err)
		}
	case "unit": // stands for a command of the unit
		host, dir := os.Getenv("HOST"), os.Getenv("DIR")
		ns, err := os.Open("/proc/self/ns/net")
		if err != nil {
			t.Fatal(err)
		}
		for view, at := range map[string]string{"/proc/thread-self/ns/mnt": dir + "/plain/netns", host: dir + "/named/netns"} {
			if err := inMountsOf(view, func() error { return nameNamespace(ns, at) }); err != nil {
				t.Fatal(err)
			}
		}
		if err := inMountsOf(host, func() error {
			return errors.Join(nameNamespace(ns, dir+"/gone/netns"), dropNamespace(dir+"/gone/netns"))
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir + "/gone"); err == nil {
			t.Error("a dropped name leaves its folder")
		}
		if err := inMountsOf(host, func() error { return dropNamespace(dir + "/never/netns") }); err != nil {
			t.Errorf("dropping what is not there: %v", err)
		}
	}
}

func TestBothUnitsAreFencedIn(t *testing.T) {
	for unit, settings := range map[string][]string{
		"brig-vm@": {
			"LimitCORE=0", "LogNamespace=brig", "SyslogLevelPrefix=no", "PrivatePIDs=yes", "TasksMax=64",
			"SystemCallFilter=~io_uring_setup io_uring_enter io_uring_register", "SystemCallErrorNumber=EPERM",
		},
		"brig-net@": {"LimitCORE=0", "StandardOutput=null", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "User=brig-net", "MemorySwapMax=0"},
	} {
		data, err := files.ReadFile("files/" + unit + ".service")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		for _, s := range settings {
			if !slices.Contains(lines, s) {
				t.Errorf("%s.service does not have %s", unit, s)
			}
		}
	}
}

func TestSudoAcceptsTheRule(t *testing.T) {
	need(t, "visudo")
	rule, err := sudoRule("some_user-1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "brig")
	if err := os.WriteFile(path, rule, 0o440); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("visudo", "-c", "-f", path).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s\n%s", err, out, rule)
	}
	if !strings.Contains(string(rule), "\nsome_user-1 ALL=(root) NOPASSWD: "+HelperPath+"\n") {
		t.Errorf("the rule is\n%s", rule)
	}
}

func TestOnlyAPlainUserNameGoesIntoTheRule(t *testing.T) {
	for _, user := range []string{"", "root", "a b", "a%b", "%wheel", "ALL", "a,b", "a\nb", "a=b", "#0", "a:b", "-a", strings.Repeat("a", 33)} {
		if rule, err := sudoRule(user); err == nil {
			t.Errorf("%q passes:\n%s", user, rule)
		}
	}
}

// release makes an archive like Firecracker's, and brig expect it.
func release(t *testing.T, names ...string) []byte {
	t.Helper()
	var data bytes.Buffer
	zip := gzip.NewWriter(&data)
	tape := tar.NewWriter(zip)
	for _, n := range names {
		text := "program " + filepath.Base(n)
		if err := tape.WriteHeader(&tar.Header{Name: n, Mode: 0o777, Size: int64(len(text)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tape.Write([]byte(text))
	}
	if err := errors.Join(tape.Close(), zip.Close()); err != nil {
		t.Fatal(err)
	}
	old := archiveSum
	sum := sha256.Sum256(data.Bytes())
	archiveSum = hex.EncodeToString(sum[:])
	t.Cleanup(func() { archiveSum = old })
	return data.Bytes()
}

var both = []string{
	"release-v1.19.0-x86_64/firecracker-v1.19.0-x86_64", "release-v1.19.0-x86_64/firecracker-v1.19.0-x86_64.debug",
	"release-v1.19.0-x86_64/jailer-v1.19.0-x86_64", "release-v1.19.0-x86_64/../../../../evil",
}

func newSystem(t *testing.T, c *calls) (System, store.Store, string) {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"etc/systemd/system", "etc/sudoers.d", "usr/local/lib", "var/lib"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	self := filepath.Join(root, "self")
	if err := os.WriteFile(self, []byte("the helper"), 0o600); err != nil {
		t.Fatal(err)
	}
	return System{Root: root, Run: c.run}, store.Store{Root: filepath.Join(root, "var/lib/brig")}, self
}

func tree(t *testing.T, root string) map[string]fs.FileMode {
	t.Helper()
	got := map[string]fs.FileMode{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, _ error) error {
		if info, err := d.Info(); err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			got[rel] = info.Mode().Perm()
		}
		return nil
	})
	return got
}

func TestSetupInstallsEverythingAndCanRunAgain(t *testing.T) {
	c := &calls{}
	sys, s, self := newSystem(t, c)
	archive := release(t, both...)
	for range 2 {
		c.list = nil
		if err := sys.Setup(context.Background(), s, "someone", self, bytes.NewReader(archive)); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]fs.FileMode{
		"self":                                        0o600,
		"etc/systemd/system/brig-net@.service":        0o644,
		"etc/systemd/system/brig-vm@.service":         0o644,
		"etc/systemd/journald@brig.conf":              0o644,
		"etc/sysusers.d/brig.conf":                    0o644,
		"etc/sudoers.d/brig":                          0o440,
		"usr/local/lib/brig/brig-helper":              0o755,
		"var/lib/brig/firecracker/1.19.0/firecracker": 0o755,
		"var/lib/brig/firecracker/1.19.0/jailer":      0o755,
	}
	got := tree(t, sys.Root)
	for path, mode := range want {
		if got[path] != mode {
			t.Errorf("%s has mode %v, want %v", path, got[path], mode)
		}
		delete(got, path)
	}
	if len(got) > 0 {
		t.Errorf("also there: %v", got)
	}
	if data, _ := os.ReadFile(filepath.Join(s.Root, "firecracker/1.19.0/firecracker")); string(data) != "program firecracker-v1.19.0-x86_64" {
		t.Errorf("firecracker is %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(sys.Root, HelperPath)); string(data) != "the helper" {
		t.Errorf("the helper is %q", data)
	}
	if info, _ := os.Stat(s.Root); info.Mode().Perm() != 0o700 {
		t.Errorf("the store has mode %v", info.Mode())
	}
	check := slices.IndexFunc(c.list, func(l string) bool { return strings.HasPrefix(l, "visudo -c") })
	users := slices.Index(c.list, "systemd-sysusers "+filepath.Join(sys.Root, "etc/sysusers.d/brig.conf"))
	reload := slices.Index(c.list, "systemctl daemon-reload")
	if check < 0 || users < 0 || reload < 0 {
		t.Errorf("it ran %v", c.list)
	}
}

func TestAWrongArchiveInstallsNothing(t *testing.T) {
	c := &calls{}
	sys, s, self := newSystem(t, c)
	good := release(t, both...)
	before := tree(t, sys.Root)
	for what, archive := range map[string][]byte{"another": append(slices.Clone(good), 0), "an empty one": nil} {
		if err := sys.Setup(context.Background(), s, "someone", self, bytes.NewReader(archive)); err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Errorf("%s: %v", what, err)
		}
	}
	incomplete := release(t, both[0])
	if err := sys.Setup(context.Background(), s, "someone", self, bytes.NewReader(incomplete)); err == nil || !strings.Contains(err.Error(), "jailer") {
		t.Errorf("an archive without the jailer: %v", err)
	}
	if err := sys.Setup(context.Background(), s, "a b", self, bytes.NewReader(good)); err == nil {
		t.Error("a strange user name passes")
	}
	if after := tree(t, sys.Root); len(after) != len(before) || len(c.list) != 0 {
		t.Errorf("it left %v and ran %v", after, c.list)
	}
}

func TestARuleThatSudoRefusesIsNotInstalled(t *testing.T) {
	c := &calls{fail: "visudo"}
	sys, s, self := newSystem(t, c)
	err := sys.Setup(context.Background(), s, "someone", self, bytes.NewReader(release(t, both...)))
	if err == nil || !strings.Contains(err.Error(), "it says why") {
		t.Errorf("%v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(sys.Root, "etc/sudoers.d")); len(entries) > 0 {
		t.Errorf("in sudoers.d there is %v", entries)
	}
}

func TestStartSetsTheLimitsFirst(t *testing.T) {
	c := &calls{}
	vm := spec.VM{Create: spec.Create{Name: "a", VCPUs: 4, MemoryMiB: 2048}}
	if err := (System{Run: c.run}).Start(context.Background(), vm); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl set-property --runtime brig-vm@a.service MemoryMax=2176M MemorySwapMax=2176M CPUQuota=400%",
		"systemctl start brig-vm@a.service",
	}
	if !slices.Equal(c.list, want) {
		t.Errorf("it ran\n%s", strings.Join(c.list, "\n"))
	}
	c = &calls{fail: "systemctl start"}
	if err := (System{Run: c.run}).Start(context.Background(), vm); err == nil || !strings.Contains(err.Error(), "journalctl --namespace=+brig -u brig-vm@a -u brig-net@a") {
		t.Errorf("a failed start: %v", err)
	}
}

func TestStopAndForget(t *testing.T) {
	c := &calls{}
	sys := System{Run: c.run}
	if err := errors.Join(sys.Stop(context.Background(), "a"), sys.Forget(context.Background(), "a")); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl stop brig-vm@a.service brig-net@a.service", "systemctl revert brig-vm@a.service"}
	if !slices.Equal(c.list, want) {
		t.Errorf("it ran %v", c.list)
	}
}

func TestUsageIsReadFromSystemdAndTheCgroup(t *testing.T) {
	root := t.TempDir()
	group := filepath.Join(root, "sys/fs/cgroup/brig.slice/brig-vm@a.service")
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(group, "memory.stat"), []byte("anon 430000000\nfile 99\nkernel 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &calls{answers: map[string]string{
		"systemctl show": "Id=brig-vm@a.service\nActiveState=active\nControlGroup=/brig.slice/brig-vm@a.service\n\n" +
			"Id=brig-vm@b.service\nActiveState=inactive\nControlGroup=\n\n" +
			"Id=brig-vm@c.service\nActiveState=deactivating\nControlGroup=/brig.slice/gone\n",
	}}
	vms := []spec.VM{{Create: spec.Create{Name: "a"}}, {Create: spec.Create{Name: "b"}}, {Create: spec.Create{Name: "c"}}}
	if err := (System{Root: root, Run: c.run}).Usage(context.Background(), vms); err != nil {
		t.Fatal(err)
	}
	if !vms[0].Running || vms[0].MemoryUsed != 430000000 || vms[1].Running || vms[1].MemoryUsed != 0 || !vms[2].Running {
		t.Errorf("%+v", vms)
	}
	if want := "systemctl show --property=Id,ActiveState,ControlGroup brig-vm@a.service brig-vm@b.service brig-vm@c.service"; c.list[0] != want {
		t.Errorf("it ran %v", c.list)
	}
	c.list = nil
	if err := (System{Run: c.run}).Usage(context.Background(), nil); err != nil || len(c.list) != 0 {
		t.Errorf("without VMs it runs %v, %v", c.list, err)
	}
}

func TestPastasNamespaceIsFoundBelowIt(t *testing.T) {
	if err := exec.Command("unshare", "-rn", "true").Run(); err != nil {
		t.Skip("this system does not let users make namespaces")
	}
	// Like pasta: a process, with one in a new namespace, with one below it.
	cmd := exec.Command("sh", "-c", "unshare -rn sh -c 'sleep 20; true'; true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	pid, err := namespaceBelow(context.Background(), cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	own, _ := os.Readlink("/proc/self/ns/net")
	if other, err := os.Readlink(filepath.Join("/proc", pid, "ns/net")); err != nil || other == own {
		t.Errorf("process %s is in %s, %v", pid, other, err)
	}
}

// The whole network of a VM, on a computer that a user namespace stands for,
// and with a process that makes a namespace as pasta does.
func TestTheNetworkOfAVMIsMade(t *testing.T) {
	if os.Getenv("BRIG_TEST_ROLE") == "" {
		if err := exec.Command("unshare", "-rmn", "true").Run(); err != nil {
			t.Skip("this system does not let users make namespaces")
		}
		need(t, "nft")
		cmd := exec.Command("unshare", "--map-root-user", "--mount", "--net", "--propagation", "shared",
			"sh", "-c", "mount -t tmpfs tmpfs /run && exec unshare --mount --propagation slave \"$0\" \"$@\"",
			os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), "BRIG_TEST_ROLE=unit")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v\n%s", err, out)
		}
		return
	}
	// Here the unit and the computer have one view. The test above is about two.
	computer = fmt.Sprintf("/proc/%d/ns/mnt", os.Getpid())
	up := fmt.Sprintf("sleep 0.2; ip link add %s type dummy; ip addr add %s dev %[1]s; ip link set %[1]s up; sleep 30", netrules.UpName, netrules.UpAddr)
	pasta := exec.Command("sh", "-c", `unshare --net sh -c "$0"; true`, up)
	pasta.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := pasta.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pasta.Process.Pid, syscall.SIGKILL); _ = pasta.Wait() })

	vm := spec.VM{Create: spec.Create{Name: "a"}} // its user is 0, the only one there is here
	for range 2 {                                 // the second time over what the first left
		if err := (System{}).NetUp(context.Background(), vm, pasta.Process.Pid); err != nil {
			t.Fatal(err)
		}
		inside := func(args ...string) string {
			out, err := exec.Command("nsenter", append([]string{"--net=" + jail.NetNS("a")}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
			return string(out)
		}
		if got := inside("ip", "-br", "addr", "show", netrules.TapName); !strings.Contains(got, netrules.TapAddr) {
			t.Errorf("the VM's device: %s", got)
		}
		if got := inside("nft", "list", "table", "inet", "brig"); !strings.Contains(got, "policy drop") || !strings.Contains(got, "100.64.0.0/10") {
			t.Errorf("the rules: %s", got)
		}
		if got := inside("cat", "/proc/sys/net/ipv4/ip_forward", "/proc/sys/net/ipv4/icmp_ratelimit"); got != "1\n0\n" {
			t.Errorf("the settings: %q", got)
		}
		inside("ip", "link", "del", netrules.TapName)
		inside("nft", "delete", "table", "inet", "brig")
	}
	if err := NetDown("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(jail.RunDir("a")); err == nil {
		t.Error("after NetDown its folder is left")
	}
}
