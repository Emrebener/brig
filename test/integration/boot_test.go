//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"
)

func TestAVMStartsStopsAndKeepsItsDisk(t *testing.T) {
	b := newBox(t)
	if got := b.guest("cat /etc/hostname; id -un; systemctl is-system-running --wait"); got != b.name+"\ndev\nrunning" {
		t.Errorf("the guest says %q; failed: %s", got, b.guest("systemctl --failed --no-legend"))
	}
	b.guest("echo kept > ~/file; sudo touch /etc/also")
	start := time.Now()
	b.brig("stop", b.name)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stopping took %v, so the guest was killed", took)
	}
	if vm, _ := b.find(); vm.Running {
		t.Error("it still runs")
	}
	b.nothingLeft()
	b.start()
	if got := b.guest("cat ~/file /etc/also"); got != "kept" {
		t.Errorf("after a restart: %q", got)
	}
}

func TestAGuestCanEndItself(t *testing.T) {
	b := newBox(t)
	_, _ = b.ask("sudo systemctl reboot")
	for range 100 {
		if vm, _ := b.find(); !vm.Running {
			b.nothingLeft()
			b.start()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("after a reboot in the guest the VM still runs")
}

func TestTheLimitsAreThoseOfTheVM(t *testing.T) {
	b := newBox(t, "--cpus", "2")
	if got := b.guest("nproc; free -m | awk '/^Mem/ { print ($2 > 900 && $2 < 1024) }'; df --output=size -BG / | tail -1 | tr -d ' '"); got != "2\n1\n5G" {
		t.Errorf("CPUs, memory and disk: %q", got)
	}
	vm, _ := b.find()
	if vm.MemoryUsed < 50e6 || vm.MemoryUsed > 1100e6 || vm.DiskUsed == 0 {
		t.Errorf("%s", pretty(vm))
	}
	if out := b.brig("ls"); !strings.Contains(out, b.name+"  running") {
		t.Errorf("%s", out)
	}
}
