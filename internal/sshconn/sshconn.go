// Package sshconn is brig's way into a running VM: SSH over vsock, with keys
// made for that one VM.
//
// Nothing of the user's own SSH set-up is used, and nothing is lent to the
// guest: no agent, no X11, no environment.
package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Emrebener/brig/internal/helper"
	"github.com/Emrebener/brig/internal/vmname"
)

const (
	keyFile    = "id_ed25519"
	knownHosts = "known_hosts"
	user       = "dev@"
)

// NewKeys makes the keys of a VM. dir gets what this side needs: the key to
// log in with, and the guest's public key, which is so known before the guest
// first boots. It returns what the guest needs.
func NewKeys(dir, name string) (authorizedKey, hostKey string, err error) {
	host := filepath.Join(dir, "host")
	for _, path := range []string{filepath.Join(dir, keyFile), host} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", path).CombinedOutput(); err != nil {
			return "", "", fmt.Errorf("ssh-keygen: %w: %s", err, bytes.TrimSpace(out))
		}
		defer os.Remove(path + ".pub")
	}
	defer os.Remove(host)
	mine, err1 := os.ReadFile(filepath.Join(dir, keyFile+".pub"))
	public, err2 := os.ReadFile(host + ".pub")
	private, err3 := os.ReadFile(host)
	if err := errors.Join(err1, err2, err3); err != nil {
		return "", "", err
	}
	line := name + " " + strings.TrimSpace(string(public)) + "\n"
	return strings.TrimSpace(string(mine)), string(private), os.WriteFile(filepath.Join(dir, knownHosts), []byte(line), 0o600)
}

func options(dir, name string) []string {
	args := []string{"-F", "none"}
	for _, o := range []string{
		"ProxyCommand=" + strings.Join(helper.Command("connect", name), " "),
		"ProxyUseFdpass=yes",
		"HostKeyAlias=" + name,
		"HostKeyAlgorithms=ssh-ed25519",
		"StrictHostKeyChecking=yes",
		"UserKnownHostsFile=" + filepath.Join(dir, knownHosts),
		"GlobalKnownHostsFile=none",
		"UpdateHostKeys=no",
		"IdentityFile=" + filepath.Join(dir, keyFile),
		"IdentitiesOnly=yes",
		"IdentityAgent=none",
		"ForwardAgent=no",
		"ForwardX11=no",
		"ControlPath=none",
		"BatchMode=yes",
		"LogLevel=ERROR",
	} {
		args = append(args, "-o", o)
	}
	return args
}

// SSH is the command line for a shell or a command in a VM. dir holds the VM's
// keys. A port in forwards is reachable on this computer's 127.0.0.1.
func SSH(dir, name string, forwards []int, tty bool, command ...string) []string {
	args := append([]string{"ssh"}, options(dir, name)...)
	if len(forwards) == 0 {
		args = append(args, "-o", "ClearAllForwardings=yes")
	} else {
		args = append(args, "-o", "ExitOnForwardFailure=yes")
	}
	for _, port := range forwards {
		args = append(args, "-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%[1]d", port))
	}
	if tty {
		args = append(args, "-t")
	} else {
		args = append(args, "-T")
	}
	args = append(args, user+name)
	if len(command) > 0 {
		args = append(append(args, "--"), command...)
	}
	return args
}

// Copy is a copy between this computer and a VM, in either direction.
type Copy struct{ Name, From, To string }

// ParseCopy finds out which side is the VM, written as NAME:PATH.
func ParseCopy(src, dst string) (Copy, error) {
	if src == "" || dst == "" {
		return Copy{}, errors.New("an empty path is no place")
	}
	from, inFrom := remote(src)
	to, inTo := remote(dst)
	switch {
	case from != "" && to != "":
		return Copy{}, errors.New("both sides are VMs: copy to this computer first")
	case from != "":
		return Copy{from, inFrom, inTo}, nil
	case to != "":
		return Copy{to, inFrom, inTo}, nil
	}
	return Copy{}, errors.New("one side has to be a VM, written as NAME:PATH")
}

// remote returns the VM's name if path is in one, and path as scp should see
// it.
func remote(path string) (name, scp string) {
	name, _, ok := strings.Cut(path, ":")
	if ok && vmname.Check(name) == nil {
		return name, user + path
	}
	if ok && !strings.Contains(name, "/") || strings.HasPrefix(path, "-") {
		path = "./" + path // or scp takes it for a computer or an option
	}
	return "", path
}

// SCP is the command line for a copy.
func SCP(dir string, c Copy) []string {
	return append(append([]string{"scp"}, options(dir, c.Name)...), "-r", "--", c.From, c.To)
}

// patience is how long a guest may take to boot.
const patience = 30 * time.Second

// Wait returns when the guest lets its user in. It asks now and then whether
// the VM still runs, and gives up when it does not.
func Wait(ctx context.Context, dir, name string, runs func() bool) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	line := SSH(dir, name, nil, false, "true")
	for try := 1; ; try++ {
		out, err := exec.CommandContext(ctx, line[0], line[1:]...).CombinedOutput()
		if err == nil {
			return nil
		}
		if try%10 == 0 && !runs() {
			return fmt.Errorf("%s has ended while it was starting: see journalctl --namespace=+brig -u brig-vm@%[1]s -u brig-net@%[1]s", name)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s runs, but does not let me in: %s: see journalctl --namespace=brig -u brig-vm@%[1]s", name, bytes.TrimSpace(out))
		case <-time.After(100 * time.Millisecond):
		}
	}
}
