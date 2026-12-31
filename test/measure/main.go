// Command measure prints the numbers in the README, as a Markdown table. It
// makes a VM with the installed brig and removes it again. It takes about four
// minutes, and wants a computer that is otherwise idle.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/sshconn"
)

const name = "measure"

func main() {
	if err := measure(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// brig runs the brig on the PATH, or the one that BRIG names. Its shell gets no
// input, so it ends as soon as it is there.
func brig(args ...string) error {
	program := os.Getenv("BRIG")
	if program == "" {
		program = "brig"
	}
	if out, err := exec.Command(program, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("brig %s: %w\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

func guest(command string) error {
	dir := filepath.Join(os.Getenv("HOME"), ".local/share/brig/vms", name)
	line := sshconn.SSH(dir, name, nil, false, command)
	if out, err := exec.Command(line[0], line[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("in the guest, %s: %w\n%s", command, err, out)
	}
	return nil
}

func vm() (spec.VM, error) {
	vms, err := helper.Helper{}.List(context.Background())
	if err != nil {
		return spec.VM{}, err
	}
	for _, v := range vms {
		if v.Name == name {
			return v, nil
		}
	}
	return spec.VM{}, fmt.Errorf("there is no VM %q", name)
}

func measure() (err error) {
	type row struct{ what, value string }
	var rows []row
	megabytes := func(what string, of func(spec.VM) int64) error {
		v, err := vm()
		if err != nil {
			return err
		}
		rows = append(rows, row{what, fmt.Sprintf("%.0f MB", float64(of(v))/1e6)})
		return nil
	}
	memory := func(v spec.VM) int64 { return v.MemoryUsed }

	start := time.Now()
	if err := brig("new", "--name", name); err != nil {
		return err
	}
	defer func() {
		if e := brig("rm", name, "--yes"); err == nil {
			err = e
		}
	}()
	rows = append(rows, row{"A new VM, to its first prompt", fmt.Sprintf("%.1f s", time.Since(start).Seconds())})
	if err := megabytes("Its disk", func(v spec.VM) int64 { return v.DiskUsed }); err != nil {
		return err
	}
	time.Sleep(20 * time.Second)
	if err := megabytes("Memory, idle", memory); err != nil {
		return err
	}

	var starts, enters []float64
	for range 5 {
		if err := brig("stop", name); err != nil {
			return err
		}
		for _, list := range []*[]float64{&starts, &enters} { // first stopped, then running
			start := time.Now()
			if err := brig("enter", name); err != nil {
				return err
			}
			*list = append(*list, time.Since(start).Seconds())
		}
	}
	median := func(list []float64) string { slices.Sort(list); return fmt.Sprintf("%.1f s", list[len(list)/2]) }
	rows = append(rows, row{"From stopped to a prompt", median(starts)}, row{"Into a running VM", median(enters)})

	for _, step := range []struct {
		what, command string
		wait          time.Duration
	}{
		{"Memory, after an `npm install` of React, webpack, ESLint, Jest and TypeScript",
			"mkdir -p ~/p && cd ~/p && npm init -y && npm install --no-fund --no-audit typescript webpack webpack-cli eslint jest express react react-dom", 10 * time.Second},
		{"Memory, with Claude Code open too, before its login", "tmux new-session -d -s c claude", 15 * time.Second},
		{"Memory, two minutes after all of it is closed", "tmux kill-server", 130 * time.Second},
	} {
		if err := guest(step.command); err != nil {
			return err
		}
		time.Sleep(step.wait)
		if err := megabytes(step.what, memory); err != nil {
			return err
		}
	}

	cpu, _ := exec.Command("sh", "-c", "sed -n 's/^model name.*: //p' /proc/cpuinfo | head -1").Output()
	kernel, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	fmt.Println("| | |\n|---|---|")
	for _, r := range rows {
		fmt.Printf("| %s | %s |\n", r.what, r.value)
	}
	fmt.Printf("\nOn %s, Linux %s, Firecracker %s. Starting and entering are the median of five runs, the rest is one. "+
		"Memory is what the VM holds on the host, without the host's own cache of its files.\n",
		strings.TrimSpace(string(cpu)), strings.TrimSpace(string(kernel)), jail.Version)
	return nil
}
