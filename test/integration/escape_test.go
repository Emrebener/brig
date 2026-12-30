//go:build integration

package integration

import (
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTheSharedImageCannotBeChanged(t *testing.T) {
	b := newBox(t)
	if out, err := b.ask("sudo dd if=/dev/zero of=/dev/vda bs=4096 count=1 oflag=direct"); err == nil {
		t.Errorf("a guest writes to the base image: %s", out)
	}
	if out, err := b.ask("sudo blockdev --setrw /dev/vda && sudo dd if=/dev/zero of=/dev/vda bs=4096 count=1 oflag=direct"); err == nil {
		t.Errorf("a guest writes to the base image after blockdev --setrw: %s", out)
	}
	if got := b.guest("sudo sha256sum /dev/vda | cut -d' ' -f1"); got != b.vm.Image {
		t.Errorf("the image is now %s, and was %s", got, b.vm.Image)
	}
}

func TestAGuestCannotRunVMs(t *testing.T) {
	b := newBox(t)
	if got := b.guest("grep -cE 'svm|vmx' /proc/cpuinfo || true; ls /dev/kvm 2>/dev/null || true"); got != "0" {
		t.Errorf("%q", got)
	}
}

// journal is the size of a journal in bytes.
func journal(t *testing.T, args ...string) float64 {
	t.Helper()
	out, err := exec.Command("journalctl", append(args, "--disk-usage")...).Output()
	m := regexp.MustCompile(`take up ([0-9.]+)([KMG])`).FindStringSubmatch(string(out))
	if err != nil || m == nil {
		t.Fatalf("journalctl: %v, %s", err, out)
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	return n * map[string]float64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30}[m[2]]
}

func TestAFloodedConsoleStaysInItsOwnSmallJournal(t *testing.T) {
	b := newBox(t)
	before := journal(t)
	_, _ = b.ask(`sudo timeout 10 sh -c 'while :; do printf "<0>"; head -c 30000 /dev/urandom | base64 -w0; echo; done > /dev/ttyS0'`)
	if after := journal(t); after-before > 20<<20 {
		t.Errorf("the computer's own journal grew by %.0f MB", (after-before)/(1<<20))
	}
	if own := journal(t, "--namespace=brig"); own > 60<<20 {
		t.Errorf("the journal of the VMs is %.0f MB", own/(1<<20))
	}
	out, _ := exec.Command("journalctl", "--namespace=brig", "-u", "brig-vm@"+b.name, "-p", "emerg", "-q", "-n", "3").Output()
	if len(strings.TrimSpace(string(out))) > 0 {
		t.Errorf("the guest chooses how urgent its lines are:\n%.300s", out)
	}
}

func TestAGuestStaysWithinItsMemory(t *testing.T) {
	b := newBox(t)
	most := int64(0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = b.ask("node --max-old-space-size=8000 -e 'const a=[];for(;;)a.push(Buffer.alloc(5e7,1))'")
	}()
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(300 * time.Millisecond):
		}
		if vm, _ := b.find(); vm.MemoryUsed > most {
			most = vm.MemoryUsed
		}
	}
	if limit := int64(1024+128) << 20; most > limit || most < 500<<20 {
		t.Errorf("at most %d MB were used, and the limit is %d", most>>20, limit>>20)
	}
	b.guest("true") // the guest ended that program, and lives
}
