//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"
)

// This takes about five minutes: the guest counts in minutes.
func TestAVMStopsWhenNobodyUsesIt(t *testing.T) {
	b := newBoxWith(t, "idle_minutes: 2\n")
	b.guest("tmux new-session -d -s work")
	time.Sleep(150 * time.Second)
	if vm, _ := b.find(); !vm.Running {
		t.Fatal("it stopped under an open tmux session")
	}
	b.guest("tmux kill-server; cat /usr/lib/*.so* > /dev/null 2>&1; true")
	before, _ := b.find()
	if !within(100*time.Second, func() bool { vm, _ := b.find(); return vm.Running && vm.MemoryUsed < before.MemoryUsed*3/4 }) {
		after, _ := b.find()
		t.Errorf("the memory of its file cache does not come back: %d MB, and before %d", after.MemoryUsed>>20, before.MemoryUsed>>20)
	}
	if !within(150*time.Second, func() bool { vm, _ := b.find(); return !vm.Running }) {
		t.Error("it still runs")
	}
	b.nothingLeft()
}

func TestOldClaudeVersionsAreGoneAfterARestart(t *testing.T) {
	b := newBox(t)
	b.guest("claude --version; cp ~/.local/bin/claude ~/.local/share/claude/versions/0.0.1")
	b.brig("stop", b.name)
	b.start()
	if got := b.guest("ls ~/.local/share/claude/versions | wc -l; ls ~/.local/share/claude/versions/0.0.1 2>/dev/null; claude --version | wc -l"); got != "1\n1" {
		t.Errorf("%q", got)
	}
}

func TestDeletedFilesGiveTheirSpaceBack(t *testing.T) {
	b := newBox(t)
	b.guest("head -c 1G /dev/urandom > ~/big; sync")
	full, _ := b.find()
	b.guest("rm ~/big; sync; sudo fstrim /overlay 2>/dev/null || true")
	if !within(20*time.Second, func() bool { vm, _ := b.find(); return vm.DiskUsed < full.DiskUsed-800<<20 }) {
		vm, _ := b.find()
		t.Errorf("%d MB, and %d with the file", vm.DiskUsed>>20, full.DiskUsed>>20)
	}
}

func TestAFullDiskCanStillBeEntered(t *testing.T) {
	b := newBox(t, "--disk", "2G")
	_, _ = b.ask("head -c 4G /dev/zero > ~/full")
	if out, err := b.ask("echo x > ~/y && cat ~/y"); err == nil && out == "x" {
		t.Fatal("the disk is not full")
	}
	b.start()
	b.brig("stop", b.name)
	b.start()
	b.guest("rm ~/full; echo x > ~/y; cat ~/y")
}

// Docker or pacman, as root, can also use up what is kept for root.
func TestADiskThatRootFilledCanStillBeEntered(t *testing.T) {
	b := newBox(t, "--disk", "2G")
	_, _ = b.ask("sudo sh -c 'head -c 4G /dev/zero > /full'")
	if out, err := b.ask("sudo sh -c 'echo x > /y && cat /y'"); err == nil && out == "x" {
		t.Fatal("the disk is not full")
	}
	b.brig("stop", b.name)
	b.start()
	b.guest("sudo rm /full; echo x > ~/y; cat ~/y")
}

func TestDockerWorksInAGuest(t *testing.T) {
	b := newBox(t)
	b.guest("sudo pacman -Sy --noconfirm --needed docker && sudo systemctl start docker")
	if got := b.guest("sudo docker run --rm hello-world"); !strings.Contains(got, "Hello from Docker!") {
		t.Errorf("%s", got)
	}
}

// The laptop sleeps, and the guest's clock stands still meanwhile.
func TestAWrongClockIsPutRight(t *testing.T) {
	b := newBox(t)
	b.guest("sudo date -s '3 hours ago'")
	if !within(30*time.Second, func() bool {
		at, err := time.Parse(time.RFC3339, b.guest("date -u +%Y-%m-%dT%H:%M:%SZ"))
		return err == nil && time.Since(at).Abs() < 5*time.Second
	}) {
		t.Errorf("after 30 seconds the guest says %s; chrony: %s", b.guest("date -u"), b.guest("chronyc -n tracking 2>&1 | head -5; systemctl status chronyd --no-pager | tail -5"))
	}
}
