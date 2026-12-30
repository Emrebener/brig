//go:build integration

package integration

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewClonesARepository(t *testing.T) {
	b := newBox(t, "https://github.com/octocat/Hello-World")
	if got := b.guest("cd ~/" + b.name + " && git status --porcelain && git remote get-url origin && ls"); got != "https://github.com/octocat/Hello-World\nREADME" {
		t.Errorf("%q", got)
	}
}

// Without the internet, or with a wrong address, there is still a VM.
func TestAFailedCloneLeavesAUsableVM(t *testing.T) {
	b := newBox(t)
	name := b.name + "x"
	out, err := b.try("new", "https://nowhere.invalid/a/b", "--name", name, "--memory", "1G")
	defer b.try("rm", name, "--yes")
	if err == nil || !strings.Contains(out, "could not clone") || !strings.Contains(out, "brig enter "+name) {
		t.Errorf("%v\n%s", err, out)
	}
	if out, err := b.try("enter", name); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestWhatIsInstalledStays(t *testing.T) {
	b := newBox(t)
	b.guest("sudo pacman -Sy --noconfirm --needed tree")
	b.brig("stop", b.name)
	b.start()
	b.guest("tree --version")
}

func TestCopyBothWays(t *testing.T) {
	b := newBox(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "in/deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "in/deep/a:b"), []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.brig("cp", filepath.Join(dir, "in"), b.name+":")
	if got := b.guest("cat ~/in/deep/a:b"); got != "text" {
		t.Errorf("in the guest: %q", got)
	}
	b.brig("cp", b.name+":in/deep", filepath.Join(dir, "out"))
	if data, err := os.ReadFile(filepath.Join(dir, "out/a:b")); err != nil || string(data) != "text" {
		t.Errorf("back here: %q, %v", data, err)
	}
}

func TestAPortIsReachableOnlyWhenAskedFor(t *testing.T) {
	b := newBox(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	b.guest(fmt.Sprintf("echo hello > ~/index.html; nohup python -m http.server %d --bind 127.0.0.1 --directory ~ >/dev/null 2>&1 &", port))
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	get := func() string {
		resp, err := http.Get(url)
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return string(data)
	}
	if got := get(); got != "" {
		t.Errorf("without -L: %q", got)
	}

	shell := exec.Command(filepath.Join(bin, "brig"), "enter", b.name, "-L", fmt.Sprint(port))
	shell.Env = append(os.Environ(), "XDG_DATA_HOME="+b.home, "XDG_CONFIG_HOME="+b.home)
	typed, err := shell.StdinPipe() // the shell lives as long as this is open
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	if !within(10*time.Second, func() bool { return get() == "hello\n" }) {
		t.Error("with -L the server does not answer")
	}
	out, _ := exec.Command("ss", "-Hltn", fmt.Sprintf("sport = :%d", port)).Output()
	if fields := strings.Fields(string(out)); len(fields) < 4 || fields[3] != fmt.Sprintf("127.0.0.1:%d", port) {
		t.Errorf("it listens more widely than on 127.0.0.1: %s", out)
	}
	typed.Close()
	if err := shell.Wait(); err != nil {
		t.Error(err)
	}
	if got := get(); got != "" {
		t.Errorf("after the shell: %q", got)
	}
}

func TestTwoTerminalsEnterAStoppedVMAtOnce(t *testing.T) {
	b := newBox(t)
	b.brig("stop", b.name)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if out, err := b.try("enter", b.name); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	b.guest("true")
}
