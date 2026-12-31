package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Emrebener/brig/internal/config"
	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/sshconn"
	"github.com/Emrebener/brig/internal/vmname"
)

func runNew(ctx context.Context, args []string, sys system) int {
	cmd := newCommand(sys, "new", "brig new URL [flags], or brig new --name NAME [flags]")
	name := cmd.String("name", "", "the `NAME` of the VM, if not that of the repository")
	cpus := cmd.Int("cpus", 0, "`N` CPUs instead of the config's")
	var memory, disk config.Size
	set := func(s *config.Size) func(string) error {
		return func(text string) (err error) { *s, err = config.ParseSize(text); return err }
	}
	cmd.Func("memory", "at most this `SIZE` of memory, such as 2G", set(&memory))
	cmd.Func("disk", "at most this `SIZE` of disk, such as 20G", set(&disk))
	words, code, ok := cmd.parse(args, 0, 1)
	if !ok {
		return code
	}
	if len(words) == 0 && *name == "" {
		return cmd.wrong("give the address of a repository, or a --name for a VM without one")
	}
	var url string
	if len(words) == 1 {
		url = words[0]
	}
	c, err := config.Load(config.Path(sys.getenv))
	if err != nil {
		return sys.fail(err)
	}
	if *cpus != 0 {
		c.CPUs = *cpus
	}
	if memory != 0 {
		c.Memory = memory
	}
	if disk != 0 {
		c.Disk = disk
	}
	if err := newVM(ctx, sys, *name, url, c); err != nil {
		return sys.fail(err)
	}
	return 0
}

func newVM(ctx context.Context, sys system, name, url string, c config.Config) error {
	if url != "" {
		if err := vmname.CheckURL(url); err != nil {
			return err
		}
		if name == "" {
			var err error
			if name, err = vmname.FromURL(url); err != nil {
				return err
			}
		}
	}
	if err := vmname.Check(name); err != nil {
		return err
	}
	vms, err := helper.Helper{}.List(ctx)
	if err != nil {
		return err
	}
	for _, vm := range vms {
		if vm.Name == name {
			return fmt.Errorf("there is already a VM %q: enter it with brig enter %s, or give another name with --name", name, name)
		}
	}

	cpus := "CPUs"
	if c.CPUs == 1 {
		cpus = "CPU"
	}
	fmt.Fprintf(sys.stdout, "Creating %s (%d %s, up to %s of memory, up to %s of disk)\n",
		name, c.CPUs, cpus, size(int(c.Memory)), size(int(c.Disk)))
	if err := makeVM(ctx, sys, name, c); err != nil {
		return err
	}
	if url != "" {
		// Without a prompt: a private repository should fail, not ask the user to
		// type a password into this VM.
		clone := fmt.Sprintf("GIT_TERMINAL_PROMPT=0 git clone -- %s ~/%s", quote(url), name)
		if code, err := attached(sys, sshconn.SSH(keysDir(sys, name), name, nil, true, clone)); err != nil || code != 0 {
			return errors.Join(err, fmt.Errorf("could not clone %s. The VM is there all the same: brig enter %s", url, name))
		}
	}
	return shell(sys, name, nil)
}

// makeVM makes a VM that is up and lets its user in, or leaves nothing.
func makeVM(ctx context.Context, sys system, name string, c config.Config) (err error) {
	dir := keysDir(sys, name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	// There is no such VM, so keys to it are left over from a removed one.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	var h helper.Helper
	made := false
	defer func() {
		if err == nil {
			return
		}
		if made {
			// Also when the reason to stop was Ctrl+C.
			err = errors.Join(err, h.Remove(context.WithoutCancel(ctx), name))
		}
		err = errors.Join(err, os.RemoveAll(dir))
	}()

	user, host, err := sshconn.NewKeys(dir, name)
	if err != nil {
		return err
	}
	// Not stopped by Ctrl+C: it takes a moment, and then it is certain whether
	// there is a VM to remove.
	if _, err := h.Create(context.WithoutCancel(ctx), spec.Create{
		Name: name, VCPUs: c.CPUs, MemoryMiB: int(c.Memory), DiskMiB: int(c.Disk), IdleMinutes: c.IdleMinutes, DNS: c.DNS,
		AuthorizedKey: user, HostKey: host,
	}); err != nil {
		return err
	}
	made = true
	return ready(ctx, sys, spec.VM{Create: spec.Create{Name: name, MemoryMiB: int(c.Memory)}})
}

// quote makes text one word for the guest's shell.
func quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
