package sshconn

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Emrebener/brig/internal/spec"
)

func TestNewKeysFitTheSpec(t *testing.T) {
	dir := t.TempDir()
	user, host, err := NewKeys(dir, "a")
	if err != nil {
		t.Fatal(err)
	}
	// The helper is strict about both, so ask its own check.
	doc := `{"name":"a","vcpus":1,"memory_mib":512,"disk_mib":1024,"idle_minutes":0,"dns":"9.9.9.9","authorized_key":"` + user +
		`","host_key":"` + strings.ReplaceAll(host, "\n", `\n`) + `"}`
	if _, err := spec.DecodeCreate(strings.NewReader(doc)); err != nil {
		t.Errorf("%v\n%s", err, doc)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"id_ed25519", "known_hosts"}) {
		t.Errorf("the folder holds %v; the guest's private key must not stay", names)
	}
	if info, _ := os.Stat(filepath.Join(dir, "id_ed25519")); info.Mode().Perm() != 0o600 {
		t.Errorf("the key has mode %v", info.Mode())
	}
	out, err := exec.Command("ssh-keygen", "-F", "a", "-f", filepath.Join(dir, "known_hosts")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ssh-ed25519") {
		t.Errorf("ssh does not find the guest's key: %v, %s", err, out)
	}
}

// opts are the options in args, without the program and the rest.
func opts(args []string) string { return strings.Join(args, " ") }

func TestSSHIsClosedToTheGuest(t *testing.T) {
	args := SSH("/keys", "a", nil, false, "true")
	want := "ssh -F none -o ProxyCommand=sudo -n /usr/local/lib/brig/brig-helper connect a -o ProxyUseFdpass=yes" +
		" -o HostKeyAlias=a -o HostKeyAlgorithms=ssh-ed25519 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/keys/known_hosts" +
		" -o GlobalKnownHostsFile=none -o UpdateHostKeys=no -o IdentityFile=/keys/id_ed25519 -o IdentitiesOnly=yes -o IdentityAgent=none" +
		" -o ForwardAgent=no -o ForwardX11=no -o ControlPath=none -o BatchMode=yes -o LogLevel=ERROR -o ClearAllForwardings=yes -T dev@a -- true"
	if got := opts(args); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, bad := range []string{"SendEnv", "SetEnv", " -A", " -X", " -Y"} {
		if strings.Contains(opts(args), bad) {
			t.Errorf("%s is there", bad)
		}
	}
	// ssh itself has to know every option.
	if out, err := exec.Command("ssh", append([]string{"-G"}, args[1:len(args)-2]...)...).CombinedOutput(); err != nil {
		t.Errorf("ssh does not take them: %v\n%s", err, out)
	} else {
		for _, line := range []string{"forwardagent no", "forwardx11 no", "stricthostkeychecking true", "identityagent none", "proxyusefdpass yes", "clearallforwardings yes"} {
			if !strings.Contains(string(out), line+"\n") {
				t.Errorf("ssh does not say %q", line)
			}
		}
	}
}

func TestPortsAreForwardedOnlyWhenAskedAndOnlyLocally(t *testing.T) {
	got := opts(SSH("/keys", "a", []int{3000, 8080}, true))
	for _, want := range []string{" -L 127.0.0.1:3000:127.0.0.1:3000 ", " -L 127.0.0.1:8080:127.0.0.1:8080 ", " -o ExitOnForwardFailure=yes ", " -t dev@a"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in %s", want, got)
		}
	}
	if strings.Contains(got, "ClearAllForwardings") {
		t.Error("the forwards are cleared again")
	}
}

func TestOneSideOfACopyIsAVM(t *testing.T) {
	for _, tc := range []struct{ src, dst, name, from, to string }{
		{"f", "a:x/y", "a", "f", "dev@a:x/y"},
		{"a:/etc/hosts", ".", "a", "dev@a:/etc/hosts", "."},
		{"a:", "dir/", "a", "dev@a:", "dir/"},
		{"./a:b", "vm-1:", "vm-1", "./a:b", "dev@vm-1:"},
		{"/tmp/a:b", "a:c", "a", "/tmp/a:b", "dev@a:c"},
		{"-f", "a:c", "a", "./-f", "dev@a:c"},
		{"A:b", "a:c", "a", "./A:b", "dev@a:c"}, // no VM is called A
	} {
		c, err := ParseCopy(tc.src, tc.dst)
		if err != nil || c.Name != tc.name || c.From != tc.from || c.To != tc.to {
			t.Errorf("%s %s: %+v, %v", tc.src, tc.dst, c, err)
		}
	}
	for _, two := range [][2]string{{"a", "b"}, {"a:x", "b:y"}, {"a:x", "a:y"}, {"", "a:x"}, {"a:x", ""}} {
		if c, err := ParseCopy(two[0], two[1]); err == nil {
			t.Errorf("%v: %+v", two, c)
		}
	}
	got := opts(SCP("/keys", Copy{Name: "a", From: "f", To: "dev@a:x"}))
	if !strings.HasPrefix(got, "scp -F none ") || !strings.HasSuffix(got, " -r -- f dev@a:x") || !strings.Contains(got, "ForwardAgent=no") {
		t.Errorf("%s", got)
	}
}

// scp follows links. In a folder from a stranger, a link could bring along
// whatever it points to, right into the VM of that stranger's code.
func TestACopyIntoAVMTakesNoLinksOutOfTheFolder(t *testing.T) {
	home := t.TempDir()
	for _, f := range []string{".ssh/id", "repo/src/a", "repo/b", "plain"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, at string) string {
		at = filepath.Join(home, at)
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	link("src/a", "repo/inside")
	link("../b", "repo/src/up-and-inside")
	link("nowhere", "repo/broken")
	for _, p := range []string{"repo", "repo/", "plain", "repo/src/a"} {
		if err := CheckSource(filepath.Join(home, p) + strings.Repeat("/", strings.Count(p, "repo/")/2)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for what, make := range map[string]func() string{
		"a file":             func() string { return link("../.ssh/id", "repo/x") },
		"a folder":           func() string { return link("../../.ssh", "repo/src/docs") },
		"a full path":        func() string { return link("/etc", "repo/etc") },
		"the folder above":   func() string { return link("..", "repo/all") },
		"by way of a folder": func() string { return link("src/../../.ssh", "repo/way") },
	} {
		at := make()
		err := CheckSource(filepath.Join(home, "repo"))
		if err == nil || !strings.Contains(err.Error(), at) {
			t.Errorf("a link to %s: %v; want an error that names %s", what, err, at)
		}
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
	}
	// A name that turns out to be a link was perhaps not meant.
	if err := CheckSource(link(".ssh", "looks-harmless")); err == nil || !strings.Contains(err.Error(), ".ssh") {
		t.Errorf("a link as the source: %v", err)
	}
	if err := CheckSource(filepath.Join(home, "missing")); err == nil {
		t.Error("a missing source passes")
	}
}

func TestInterruptedIsNotBroken(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Wait(ctx, t.TempDir(), "a", func() bool { return true }); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
