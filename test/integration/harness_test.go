//go:build integration

// Package integration tests brig as it is installed, with real VMs. It needs
// brig setup and brig build to have run, and starts one VM at a time.
//
//	go test -tags integration -p 1 ./test/integration
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/sshconn"
)

var bin string // the folder with brig and brig-helper, just built

func TestMain(m *testing.M) {
	os.Exit(func() int {
		// Tests that need root run as a program that was built before.
		if bin = os.Getenv("BRIG_BIN"); bin != "" {
			return m.Run()
		}
		var err error
		if bin, err = os.MkdirTemp("", "brig-bin-"); err != nil {
			panic(err)
		}
		defer os.RemoveAll(bin)
		build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, "./cmd/...")
		build.Dir, build.Env = "../..", append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Printf("%v\n%s", err, out)
			return 1
		}
		if out, err := exec.Command(filepath.Join(bin, "brig"), "doctor").CombinedOutput(); err != nil {
			fmt.Printf("this computer is not ready for the tests:\n%s", out)
			return 1
		}
		return m.Run()
	}())
}

// box is a VM for one test, with settings and keys of its own.
type box struct {
	t    *testing.T
	name string
	home string
	vm   spec.VM
}

// newBox makes a VM and starts it. It is removed when the test ends.
func newBox(t *testing.T, flags ...string) *box {
	t.Helper()
	return newBoxWith(t, "", flags...)
}

// newBoxWith makes one with this config file.
func newBoxWith(t *testing.T, config string, flags ...string) *box {
	t.Helper()
	b := &box{t: t, name: fmt.Sprintf("it-%06x", rand.IntN(1<<24)), home: t.TempDir()}
	if config != "" {
		path := filepath.Join(b.home, "brig", "config.yaml")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(config), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, ok := b.find(); ok {
			b.brig("rm", b.name, "--yes")
		}
		b.nothingLeft()
	})
	// Its shell gets no input, so it ends at once.
	b.brig(append([]string{"new", "--name", b.name, "--memory", "1G", "--disk", "5G"}, flags...)...)
	vm, ok := b.find()
	if !ok || !vm.Running {
		t.Fatalf("after brig new: %+v", vm)
	}
	b.vm = vm
	return b
}

// try runs brig and returns what it says.
func (b *box) try(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "brig"), args...)
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+b.home, "XDG_CONFIG_HOME="+b.home)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (b *box) brig(args ...string) string {
	b.t.Helper()
	out, err := b.try(args...)
	if err != nil {
		b.t.Fatalf("brig %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (b *box) find() (spec.VM, bool) {
	b.t.Helper()
	vms, err := helper.Helper{}.List(context.Background())
	if err != nil {
		b.t.Fatal(err)
	}
	for _, vm := range vms {
		if vm.Name == b.name {
			return vm, true
		}
	}
	return spec.VM{}, false
}

func (b *box) keys() string { return filepath.Join(b.home, "brig", "vms", b.name) }

// ask runs a command in the guest, as its user.
func (b *box) ask(command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	line := sshconn.SSH(b.keys(), b.name, nil, false, command)
	out, err := exec.CommandContext(ctx, line[0], line[1:]...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (b *box) guest(command string) string {
	b.t.Helper()
	out, err := b.ask(command)
	if err != nil {
		b.t.Fatalf("in the guest, %s: %v\n%s", command, err, out)
	}
	return out
}

func (b *box) start() {
	b.t.Helper()
	b.brig("enter", b.name)
}

// nothingLeft checks that a stopped VM has left no trace that a user can see.
// What only root sees is checked by nothingLeftForRoot. A VM that ended by
// itself takes a moment longer to be gone.
func (b *box) nothingLeft() {
	b.t.Helper()
	var left string
	if !within(10*time.Second, func() bool { left = b.left(); return left == "" }) {
		b.t.Error(left)
	}
}

func (b *box) left() string {
	out, err := exec.Command("systemctl", "list-units", "--all", "--no-legend", "--plain", "brig-*@"+b.name+".service").CombinedOutput()
	if err != nil || len(strings.TrimSpace(string(out))) > 0 {
		return fmt.Sprintf("units are left: %v\n%s", err, out)
	}
	if _, err := os.Lstat("/run/brig/" + b.name); err == nil {
		return "/run/brig/" + b.name + " is left"
	}
	if b.vm.UID != 0 {
		if out, _ := exec.Command("ps", "-o", "pid,args", "--no-headers", "-u", fmt.Sprint(b.vm.UID)).Output(); len(out) > 0 {
			return "processes of its user are left:\n" + string(out)
		}
	}
	return ""
}

// within waits until f is true.
func within(limit time.Duration, f func() bool) bool {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if f() {
			return true
		}
	}
	return false
}

func pretty(v any) string { data, _ := json.MarshalIndent(v, "", " "); return string(data) }
