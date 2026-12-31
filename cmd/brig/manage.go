package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Emrebener/brig/internal/config"
	"github.com/Emrebener/brig/internal/doctor"
	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/spec"
)

// row is a VM as brig ls shows it.
type row struct {
	Name        string     `json:"name"`
	Running     bool       `json:"running"`
	CPUs        int        `json:"cpus"`
	MemoryMiB   int        `json:"memory_mib"`
	DiskMiB     int        `json:"disk_mib"`
	MemoryUsed  int64      `json:"memory_used"`
	DiskUsed    int64      `json:"disk_used"`
	Created     time.Time  `json:"created"`
	LastEntered *time.Time `json:"last_entered,omitempty"`
	Damaged     bool       `json:"damaged,omitempty"`
}

func rowOf(sys system, vm spec.VM) row {
	r := row{vm.Name, vm.Running, vm.VCPUs, vm.MemoryMiB, vm.DiskMiB, vm.MemoryUsed, vm.DiskUsed, vm.Created, nil, vm.Damaged}
	if data, err := os.ReadFile(filepath.Join(keysDir(sys, vm.Name), enteredMark)); err == nil {
		if at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); err == nil {
			r.LastEntered = &at
		}
	}
	return r
}

func (r row) entered() string {
	if r.LastEntered == nil {
		return "never"
	}
	return ago(time.Since(*r.LastEntered))
}

func runList(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "ls", "brig ls [--json]")
	asJSON := cmd.Bool("json", false, "for programs")
	if _, code, ok := cmd.parse(args, 0, 0); !ok {
		return code
	}
	vms, err := helper.Helper{}.List(ctx)
	if err != nil {
		return sys.fail(err)
	}
	rows := []row{}
	for _, vm := range vms {
		rows = append(rows, rowOf(sys, vm))
	}
	slices.SortStableFunc(rows, func(a, b row) int { // the last entered first
		switch {
		case a.LastEntered == nil && b.LastEntered == nil:
			return 0
		case a.LastEntered == nil:
			return 1
		case b.LastEntered == nil:
			return -1
		}
		return b.LastEntered.Compare(*a.LastEntered)
	})
	if *asJSON {
		out := json.NewEncoder(sys.stdout)
		out.SetIndent("", "  ")
		if err := out.Encode(rows); err != nil {
			return sys.fail(err)
		}
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(sys.stdout, "No VMs yet. Make one: brig new URL")
		return 0
	}
	w := tabwriter.NewWriter(sys.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tMEMORY\tDISK\tLAST ENTERED")
	for _, r := range rows {
		state, memory := "stopped", "-"
		if r.Running {
			state, memory = "running", amount(r.MemoryUsed)
		}
		if r.Damaged {
			state = "damaged"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.Name, state, memory, amount(r.DiskUsed), r.entered())
	}
	if err := w.Flush(); err != nil {
		return sys.fail(err)
	}
	return 0
}

// amount writes a number of bytes.
func amount(bytes int64) string {
	if bytes >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
	}
	return fmt.Sprintf("%.0f MB", float64(bytes)/1e6)
}

// ago writes how long something is in the past.
func ago(d time.Duration) string {
	n, unit := 0, ""
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		n, unit = int(d/time.Minute), "minute"
	case d < 48*time.Hour:
		n, unit = int(d/time.Hour), "hour"
	default:
		n, unit = int(d/(24*time.Hour)), "day"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", n, unit)
}

func runStop(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "stop", "brig stop NAME")
	words, code, ok := cmd.parse(args, 1, 1)
	if !ok {
		return code
	}
	vm, err := find(ctx, words[0])
	if err != nil {
		return sys.fail(err)
	}
	if !vm.Running {
		fmt.Fprintf(sys.stdout, "%s is not running.\n", vm.Name)
		return 0
	}
	if err := (helper.Helper{}).Stop(ctx, vm.Name); err != nil {
		return sys.fail(err)
	}
	fmt.Fprintf(sys.stdout, "Stopped %s.\n", vm.Name)
	return 0
}

func runRemove(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "rm", "brig rm NAME [--yes]")
	yes := cmd.Bool("yes", false, "do not ask")
	words, code, ok := cmd.parse(args, 1, 1)
	if !ok {
		return code
	}
	vm, err := find(ctx, words[0])
	if err != nil {
		return sys.fail(err)
	}
	if !*yes {
		if !sys.terminal {
			return sys.fail(errors.New("brig rm asks before it deletes a VM, and nobody can answer here: use --yes"))
		}
		answer := sys.ask(ctx, fmt.Sprintf("Delete %s (%s, last entered %s) and everything in it? [y/N] ",
			vm.Name, amount(vm.DiskUsed), rowOf(sys, vm).entered()))
		if a := strings.ToLower(answer); a != "y" && a != "yes" {
			fmt.Fprintln(sys.stdout, "Nothing is deleted.")
			return 1
		}
	}
	if err := (helper.Helper{}).Remove(ctx, vm.Name); err != nil {
		return sys.fail(err)
	}
	if err := os.RemoveAll(keysDir(sys, vm.Name)); err != nil {
		return sys.fail(err)
	}
	fmt.Fprintf(sys.stdout, "Removed %s.\n", vm.Name)
	return 0
}

func runDoctor(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "doctor", "brig doctor")
	if _, code, ok := cmd.parse(args, 0, 0); !ok {
		return code
	}
	c, err := config.Load(config.Path(sys.getenv))
	if err != nil {
		return sys.fail(err)
	}
	env := doctor.Env{
		MemoryMiB: int(c.Memory), LookPath: exec.LookPath,
		Call:     func() error { _, err := helper.Helper{}.List(ctx); return err },
		Buildx:   func() error { return exec.CommandContext(ctx, "docker", "buildx", "version").Run() },
		FreeDisk: freeDisk,
	}
	if self, err := executable(); err == nil {
		if self, err = filepath.EvalSymlinks(self); err == nil {
			env.Helper = filepath.Join(filepath.Dir(self), "brig-helper")
		}
	}
	code := 0
	for _, r := range doctor.Checks(env) {
		mark := "ok   "
		switch {
		case !r.OK && r.Warn:
			mark = "note "
		case !r.OK:
			mark, code = "WRONG", 1
		}
		fmt.Fprintf(sys.stdout, "%s  %s: %s\n", mark, r.Name, r.Detail)
		if r.Fix != "" {
			fmt.Fprintf(sys.stdout, "       → %s\n", r.Fix)
		}
	}
	return code
}
