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

// Whoever comes back in the second in which the VM goes to sleep still gets in.
func TestAVMThatIsStoppingCanBeEntered(t *testing.T) {
	b := newBox(t)
	for _, wait := range []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond} {
		stopped := make(chan error, 1)
		go func() { _, err := b.ask("sudo systemctl reboot"); stopped <- err }()
		time.Sleep(wait + 300*time.Millisecond)
		// The guest may still take a connection just before it ends.
		if out, err := b.try("enter", b.name); err != nil {
			if out, err = b.try("enter", b.name); err != nil {
				t.Errorf("%v after the guest began to stop: %v\n%s", wait, err, out)
			}
		}
		<-stopped
		b.brig("enter", b.name)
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
