package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Emrebener/brig/internal/helper"
)

// world is a home folder, with a sudo and an ssh that note how they are called.
type world struct {
	home string
	env  map[string]string
}

func newWorld(t *testing.T) world {
	t.Helper()
	dir := t.TempDir()
	w := world{home: dir, env: map[string]string{"HOME": dir}}
	write(t, dir+"/vms", "[]")
	w.program(t, "sudo", `
case "$*" in
*" list") cat `+dir+`/vms ;;
*" create") cat > `+dir+`/spec; echo '{"name":"x"}' ;;
esac`)
	w.program(t, "ssh", "")
	w.program(t, "scp", "")
	t.Setenv("PATH", dir+"/bin:"+os.Getenv("PATH"))
	return w
}

// program puts a program first on the PATH. It notes its name and arguments.
func (w world) program(t *testing.T, name, script string) {
	t.Helper()
	write(t, w.home+"/bin/"+name, "#!/bin/sh\necho \""+name+" $*\" >> "+w.home+"/calls\n"+script+"\n")
	if err := os.Chmod(w.home+"/bin/"+name, 0o755); err != nil {
		t.Fatal(err)
	}
}

func (w world) run(args ...string) (int, string, string) { return runWith(w.env, args...) }

// calls are the programs that ran, with the helper's path and ssh's options
// left out.
func (w world) calls() (short []string) {
	data, _ := os.ReadFile(w.home + "/calls")
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(strings.Replace(line, strings.Join(helper.Command(), " "), "helper", 1))
		if at := strings.Index(line, " dev@"); strings.HasPrefix(line, "ssh ") && at > 0 {
			line = "ssh" + line[at:]
		}
		short = append(short, line)
	}
	return short
}

func (w world) spec(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(w.home + "/spec")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("it ran\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

const shellIn = " -- cd ~/%s 2>/dev/null || cd; exec bash -l"

func TestNewMakesClonesAndEnters(t *testing.T) {
	w := newWorld(t)
	code, out, errs := w.run("new", "https://github.com/someone/Sketchy_Repo.git")
	if code != 0 {
		t.Fatal(errs)
	}
	expect(t, w.calls(),
		"helper list", "helper create", "helper start sketchy-repo",
		"ssh dev@sketchy-repo -- true",
		"ssh dev@sketchy-repo -- GIT_TERMINAL_PROMPT=0 git clone -- 'https://github.com/someone/Sketchy_Repo.git' ~/sketchy-repo",
		"ssh dev@sketchy-repo"+strings.ReplaceAll(shellIn, "%s", "sketchy-repo"),
	)
	if want := "Creating sketchy-repo (4 CPUs, up to 2 GB of memory, up to 20 GB of disk)\n"; !strings.HasPrefix(out, want) {
		t.Errorf("it says %q", out)
	}
	for _, want := range []string{`"name":"sketchy-repo"`, `"vcpus":4`, `"memory_mib":2048`, `"disk_mib":20480`, `"idle_minutes":15`, `"dns":"9.9.9.9"`, "OPENSSH PRIVATE KEY"} {
		if !strings.Contains(w.spec(t), want) {
			t.Errorf("%s is not in the spec %s", want, w.spec(t))
		}
	}
	if _, err := os.Stat(w.home + "/.local/share/brig/vms/sketchy-repo/id_ed25519"); err != nil {
		t.Error(err)
	}
}

func TestFlagsWinOverTheConfig(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/.config/brig/config.yaml", "cpus: 2\nmemory: 1G\ndisk: 10G\n")
	if code, out, errs := w.run("new", "--name", "x", "--memory", "512M", "--cpus=1"); code != 0 || !strings.Contains(out, "1 CPU, up to 512 MB of memory, up to 10 GB of disk") {
		t.Errorf("%d, %q, %q", code, out, errs)
	}
	for _, want := range []string{`"vcpus":1`, `"memory_mib":512`, `"disk_mib":10240`} {
		if !strings.Contains(w.spec(t), want) {
			t.Errorf("%s is not in the spec", want)
		}
	}
	// Without a repository there is nothing to clone.
	for _, c := range w.calls() {
		if strings.Contains(c, "git clone") {
			t.Errorf("it ran %s", c)
		}
	}
}

func TestNewRefusesBeforeItMakesAnything(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"taken"}]`)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"new"}, 2, "--name"},
		{[]string{"new", "https://github.com/a/taken"}, 1, "--name"},
		{[]string{"new", "git@github.com:a/b"}, 1, "public repositories over HTTPS"},
		{[]string{"new", "https://github.com/a/b", "c"}, 2, `"c"`},
		{[]string{"new", "--name", "A B"}, 1, "cannot be a name"},
		{[]string{"new", "--name", "x", "--memory", "2"}, 2, "2G"},
	} {
		code, _, errs := w.run(tc.args...)
		if code != tc.code || !strings.Contains(errs, tc.want) {
			t.Errorf("%v: %d, %q", tc.args, code, errs)
		}
	}
	for _, c := range w.calls() {
		if c != "helper list" {
			t.Errorf("it ran %s", c)
		}
	}
	if left, _ := filepath.Glob(w.home + "/.local/share/brig/vms/*"); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestAFailedCreateLeavesNoKeys(t *testing.T) {
	w := newWorld(t)
	w.program(t, "sudo", `case "$*" in *" list") echo "[]" ;; *) echo "no room" >&2; exit 1 ;; esac`)
	if code, _, errs := w.run("new", "--name", "x"); code != 1 || !strings.Contains(errs, "no room") {
		t.Errorf("%d, %q", code, errs)
	}
	entries, _ := os.ReadDir(w.home + "/.local/share/brig/vms")
	if len(entries) > 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestAFailedStartRemovesTheVMAgain(t *testing.T) {
	w := newWorld(t)
	w.program(t, "sudo", `case "$*" in *" list") echo "[]" ;; *" create") cat >/dev/null; echo '{"name":"x"}' ;; *" start x") echo "it does not start" >&2; exit 1 ;; esac`)
	if code, _, errs := w.run("new", "--name", "x"); code != 1 || !strings.Contains(errs, "it does not start") {
		t.Errorf("%d, %q", code, errs)
	}
	expect(t, w.calls(), "helper list", "helper create", "helper start x", "helper remove x")
	if entries, _ := os.ReadDir(w.home + "/.local/share/brig/vms"); len(entries) > 0 {
		t.Errorf("left behind: %v", entries)
	}
}

func TestAVMThatEndsWhileItStartsIsNotWaitedFor(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1}]`)
	w.program(t, "ssh", "exit 255")
	start := time.Now()
	code, _, errs := w.run("enter", "a")
	if code != 1 || !strings.Contains(errs, "has ended while it was starting") || !strings.Contains(errs, "journalctl") {
		t.Errorf("%d, %q", code, errs)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestAFailedCloneKeepsTheVM(t *testing.T) {
	w := newWorld(t)
	w.program(t, "ssh", `case "$*" in *"git clone"*) exit 128 ;; esac`)
	code, _, errs := w.run("new", "https://github.com/a/b")
	if code != 1 || !strings.Contains(errs, "clone") || !strings.Contains(errs, "brig enter b") {
		t.Errorf("%d, %q", code, errs)
	}
	for _, c := range w.calls() {
		if strings.Contains(c, "remove") || strings.Contains(c, "exec bash") {
			t.Errorf("it ran %s", c)
		}
	}
}

func TestEnterStartsWhatIsStopped(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1},{"name":"b","memory_mib":1,"running":true}]`)
	for _, name := range []string{"a", "b"} {
		if code, _, errs := w.run("enter", name); code != 0 || errs != "" {
			t.Errorf("%s: %d, %q", name, code, errs)
		}
	}
	expect(t, w.calls(),
		"helper list", "helper start a", "ssh dev@a -- true", "ssh dev@a"+strings.ReplaceAll(shellIn, "%s", "a"),
		"helper list", "helper start b", "ssh dev@b -- true", "ssh dev@b"+strings.ReplaceAll(shellIn, "%s", "b"),
	)
}

func TestEnterForwardsPorts(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1,"running":true}]`)
	if code, _, errs := w.run("enter", "a", "-L", "3000", "-L", "8080"); code != 0 {
		t.Fatal(errs)
	}
	data, _ := os.ReadFile(w.home + "/calls")
	if !strings.Contains(string(data), "-L 127.0.0.1:3000:127.0.0.1:3000 -L 127.0.0.1:8080:127.0.0.1:8080 -t dev@a") {
		t.Errorf("%s", data)
	}
	for _, port := range []string{"0", "65536", "x", "80:80", "-1"} {
		if code, _, errs := w.run("enter", "a", "-L", port); code != 2 || !strings.Contains(errs, "port") {
			t.Errorf("-L %s: %d, %q", port, code, errs)
		}
	}
}

func TestEnterWarnsWhenMemoryIsShort(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":99999999}]`)
	if code, _, errs := w.run("enter", "a"); code != 0 || !strings.Contains(errs, "memory") {
		t.Errorf("%d, %q; want a warning, and to go on", code, errs)
	}
}

func TestTheShellsOwnExitCodeIsNoFailure(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1,"running":true}]`)
	w.program(t, "ssh", `case "$*" in *"exec bash"*) exit 130 ;; esac`)
	if code, _, errs := w.run("enter", "a"); code != 0 || errs != "" {
		t.Errorf("after a shell that ended with 130: %d, %q", code, errs)
	}
	w.program(t, "ssh", `case "$*" in *"exec bash"*) exit 255 ;; esac`)
	if code, _, _ := w.run("enter", "a"); code != 1 {
		t.Errorf("after a broken connection: %d", code)
	}
}

func TestAnUnknownNameListsTheKnownOnes(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a"},{"name":"b"}]`)
	for _, args := range [][]string{{"enter", "c"}, {"cp", "c:x", "."}} {
		if code, _, errs := w.run(args...); code != 1 || !strings.Contains(errs, "a, b") {
			t.Errorf("%v: %d, %q", args, code, errs)
		}
	}
	write(t, w.home+"/vms", `[]`)
	if code, _, errs := w.run("enter", "c"); code != 1 || !strings.Contains(errs, "brig new") {
		t.Errorf("without VMs: %d, %q", code, errs)
	}
}

func TestCopyStartsTheVMToo(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1}]`)
	write(t, w.home+"/f", "x")
	t.Chdir(w.home)
	if code, _, errs := w.run("cp", "f", "a:x"); code != 0 {
		t.Fatal(errs)
	}
	calls := w.calls()
	if len(calls) != 4 || calls[1] != "helper start a" || !strings.HasSuffix(calls[3], " -r -- f dev@a:x") {
		t.Errorf("it ran %v", calls)
	}
	if code, _, errs := w.run("cp", "f", "g"); code != 2 || !strings.Contains(errs, "NAME:PATH") {
		t.Errorf("without a VM: %d, %q", code, errs)
	}
}

func TestALinkInAFolderStopsACopyIntoAVM(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1,"running":true}]`)
	write(t, w.home+"/.ssh/id", "secret")
	write(t, w.home+"/repo/f", "x")
	if err := os.Symlink("../.ssh", w.home+"/repo/docs"); err != nil {
		t.Fatal(err)
	}
	code, _, errs := w.run("cp", w.home+"/repo", "a:")
	if code != 1 || !strings.Contains(errs, "repo/docs") {
		t.Errorf("%d, %q", code, errs)
	}
	if calls := w.calls(); len(calls) != 0 {
		t.Errorf("it ran %v", calls)
	}
}

func TestEnterWarnsWhenTheDiskIsNearlyFull(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","memory_mib":1,"running":true}]`)
	old := freeDisk
	t.Cleanup(func() { freeDisk = old })
	freeDisk = func() (int64, bool) { return 1500e6, true }
	if code, _, errs := w.run("enter", "a"); code != 0 || !strings.Contains(errs, "1.5 GB") || !strings.Contains(errs, "disk") {
		t.Errorf("%d, %q; want a warning, and to go on", code, errs)
	}
	freeDisk = func() (int64, bool) { return 50e9, true }
	if _, _, errs := w.run("enter", "a"); errs != "" {
		t.Errorf("with room: %q", errs)
	}
}
