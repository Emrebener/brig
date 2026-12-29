// Package helper is how brig talks to brig-helper, its part that runs as root.
package helper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/Emrebener/brig/internal/hostsys"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

// ErrNotSetUp is for a computer on which the helper cannot be called.
var ErrNotSetUp = errors.New("brig's root part is not installed, or not for you: run brig setup")

// Helper calls the installed helper.
type Helper struct{}

// Command is the helper's command line, for others to run.
func Command(words ...string) []string {
	return append([]string{"sudo", "-n", hostsys.HelperPath}, words...)
}

func (Helper) call(ctx context.Context, stdin io.Reader, words ...string) ([]byte, error) {
	line := Command(words...)
	cmd := exec.CommandContext(ctx, line[0], line[1:]...)
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errs
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), nil
	}
	said := strings.TrimSpace(errs.String())
	switch {
	case strings.HasPrefix(said, "sudo:"): // sudo's own words, not the helper's
		return nil, ErrNotSetUp
	case said != "":
		return nil, errors.New(said)
	}
	return nil, fmt.Errorf("brig-helper %s: %w", words[0], err)
}

// Create makes a VM.
func (h Helper) Create(ctx context.Context, c spec.Create) (vm spec.VM, err error) {
	doc, err := json.Marshal(c)
	if err != nil {
		return vm, err
	}
	out, err := h.call(ctx, bytes.NewReader(doc), "create")
	if err != nil {
		return vm, err
	}
	return vm, json.Unmarshal(out, &vm)
}

// List lists the VMs, sorted by name.
func (h Helper) List(ctx context.Context) (vms []spec.VM, err error) {
	out, err := h.call(ctx, nil, "list")
	if err != nil {
		return nil, err
	}
	return vms, json.Unmarshal(out, &vms)
}

// Start, Stop and Remove do so with a VM. Remove stops it first.
func (h Helper) Start(ctx context.Context, name string) error {
	_, err := h.call(ctx, nil, "start", name)
	return err
}

func (h Helper) Stop(ctx context.Context, name string) error {
	_, err := h.call(ctx, nil, "stop", name)
	return err
}

func (h Helper) Remove(ctx context.Context, name string) error {
	_, err := h.call(ctx, nil, "remove", name)
	return err
}

// Install gives the helper an image or a kernel, for the VMs made from now on.
// Those that no VM uses any more are deleted.
func (h Helper) Install(ctx context.Context, k store.Kind, path string) error {
	sum, err := Sum(path)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = h.call(ctx, f, "install", string(k), sum)
	return err
}

// Sum is the SHA-256 of a file.
func Sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
