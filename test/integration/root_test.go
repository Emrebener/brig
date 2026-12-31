//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests look at a VM, and break it, in ways that only root can. Build
// them as a user, and run them as root:
//
//	go build -o /tmp/it/ ./cmd/... && go test -c -tags integration -o /tmp/it/test ./test/integration
//	sudo BRIG_BIN=/tmp/it /tmp/it/test -test.v -test.run Root
func needRoot(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
}

const storeDir = "/var/lib/brig"

func mainPID(t *testing.T, unit string) int {
	t.Helper()
	out, err := exec.Command("systemctl", "show", "-P", "MainPID", unit).Output()
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid == 0 {
		t.Fatalf("%s has no process: %v", unit, err)
	}
	return pid
}

func (b *box) firecracker() int { b.t.Helper(); return mainPID(b.t, "brig-vm@"+b.name+".service") }

// nothingLeftForRoot checks what is left of a VM that is not running, in the
// places that only root sees.
func (b *box) nothingLeftForRoot() {
	b.t.Helper()
	b.nothingLeft()
	if _, err := os.Lstat(filepath.Join(storeDir, "jail/firecracker", b.name)); err == nil {
		b.t.Error("its jail is left")
	}
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	if strings.Contains(string(mounts), "/run/brig/"+b.name) {
		b.t.Error("its network namespace is still mounted")
	}
}

func (b *box) hasEnded() bool {
	out, _ := exec.Command("systemctl", "is-active", "brig-vm@"+b.name, "brig-net@"+b.name).Output()
	for state := range strings.FieldsSeq(string(out)) {
		if state != "inactive" && state != "failed" && state != "unknown" {
			return false // also while it is still deactivating
		}
	}
	return true
}

func TestRootTheJailIsLocked(t *testing.T) {
	needRoot(t)
	b := newBox(t)
	pid := b.firecracker()
	proc := fmt.Sprintf("/proc/%d/", pid)
	data, err := os.ReadFile(proc + "status")
	if err != nil {
		t.Fatal(err)
	}
	status := regexp.MustCompile(`[ \t]+`).ReplaceAllString(string(data), " ")
	id := fmt.Sprint(b.vm.UID)
	for _, want := range []string{
		"Uid: " + strings.Repeat(id+" ", 3) + id, "Gid: " + strings.Repeat(id+" ", 3) + id,
		"CapInh: 0000000000000000", "CapPrm: 0000000000000000", "CapEff: 0000000000000000", "CapAmb: 0000000000000000",
		"NoNewPrivs: 1", "Seccomp: 2",
	} {
		if !strings.Contains(status, "\n"+want+"\n") {
			t.Errorf("its status does not have %q", want)
		}
	}
	if m := regexp.MustCompile(`\nGroups: ([^\n]*)`).FindStringSubmatch(status); m != nil && strings.Trim(m[1], " "+id) != "" {
		t.Errorf("it is also in the groups %s", m[1])
	}
	for _, kind := range []string{"net", "pid", "mnt"} {
		own, _ := os.Readlink(proc + "ns/" + kind)
		if host, _ := os.Readlink("/proc/1/ns/" + kind); own == host || own == "" {
			t.Errorf("it shares the %s namespace of the computer", kind)
		}
	}
	var names []string
	entries, err := os.ReadDir(proc + "root")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// firecracker.pid and dev are the jailer's.
	want := []string{"base.squashfs", "config.json", "dev", "disk.ext4", "firecracker", "firecracker.pid", "run", "vmlinux"}
	if !slices.Equal(names, want) {
		t.Errorf("in its root folder there is %v", names)
	}
	limits, _ := os.ReadFile(proc + "limits")
	for _, want := range []string{`Max open files +1024 +1024 `, `Max core file size +0 +0 `} {
		if !regexp.MustCompile(want).Match(limits) {
			t.Errorf("its limits do not have %q:\n%s", want, limits)
		}
	}
	for _, f := range []string{"base.squashfs", "vmlinux"} {
		info, err := os.Stat(filepath.Join(proc, "root", f))
		if err != nil || info.Mode().Perm() != 0o444 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			t.Errorf("%s could be written: %v, %v", f, info.Mode(), err)
		}
	}
}

// Whatever is killed, everything ends, nothing is left, and the VM starts
// again with its files.
func TestRootNothingIsLeftAfterAKill(t *testing.T) {
	needRoot(t)
	b := newBox(t)
	b.guest("echo kept > ~/file; sync")
	for what, unit := range map[string]string{"Firecracker": "brig-vm@", "pasta": "brig-net@"} {
		if err := syscall.Kill(mainPID(t, unit+b.name+".service"), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		if !within(40*time.Second, b.hasEnded) {
			t.Errorf("after %s was killed, something still runs", what)
		}
		b.nothingLeftForRoot()
		b.start()
		if got := b.guest("cat ~/file"); got != "kept" {
			t.Errorf("after %s was killed, the file holds %q", what, got)
		}
	}
}

func TestRootAKillAtAnyMomentIsHarmless(t *testing.T) {
	needRoot(t)
	b := newBox(t)
	b.guest("echo kept > ~/file; sync")
	b.brig("stop", b.name)
	for round := range 20 {
		start := exec.Command("systemctl", "start", "brig-vm@"+b.name)
		if err := start.Start(); err != nil {
			t.Fatal(err)
		}
		after := time.Duration(rand.IntN(1500)) * time.Millisecond
		time.Sleep(after)
		// Every process of both units, at once.
		_ = exec.Command("systemctl", "kill", "--signal=KILL", "brig-vm@"+b.name, "brig-net@"+b.name).Run()
		_ = start.Wait()
		if !within(40*time.Second, b.hasEnded) {
			_ = exec.Command("systemctl", "stop", "brig-vm@"+b.name, "brig-net@"+b.name).Run()
		}
		b.nothingLeftForRoot()
		if t.Failed() {
			t.Fatalf("in round %d, killed after %v", round, after)
		}
	}
	b.start()
	if got := b.guest("cat ~/file; systemctl is-system-running --wait"); got != "kept\nrunning" {
		t.Errorf("after 20 kills: %q", got)
	}
}

// After a power cut the jail is still there, and /run is empty.
func TestRootAVMStartsAfterAPowerCut(t *testing.T) {
	needRoot(t)
	b := newBox(t)
	b.guest("echo kept > ~/file; sync")
	b.brig("stop", b.name)
	stale := filepath.Join(storeDir, "jail/firecracker", b.name, "root")
	if err := os.MkdirAll(filepath.Join(stale, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(storeDir, "vms", b.name, "disk.ext4"), filepath.Join(stale, "disk.ext4")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"firecracker", "firecracker.pid", "run/v.sock"} {
		if err := os.WriteFile(filepath.Join(stale, f), []byte("1"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b.start()
	if got := b.guest("cat ~/file"); got != "kept" {
		t.Errorf("the file holds %q", got)
	}
}

func TestRootRemoveLeavesNoDisk(t *testing.T) {
	needRoot(t)
	b := newBox(t)
	disk := inode(t, filepath.Join(storeDir, "vms", b.name, "disk.ext4"))
	b.brig("rm", b.name, "--yes")
	b.nothingLeftForRoot()
	_ = filepath.WalkDir(storeDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && inode(t, path) == disk {
			t.Errorf("the disk is still at %s", path)
		}
		return nil
	})
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}
