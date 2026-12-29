// Command brig-helper is the part of brig that runs as root. brig calls it
// through sudo, and systemd calls it for each VM.
//
// It has a fixed list of verbs. It takes the name of a VM, or a small document
// that it checks itself, and never a path.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
	"github.com/Emrebener/brig/internal/vmname"
)

// helperProgram is a run of the helper, with what it has of the world.
type helperProgram struct {
	store          store.Store
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string
	now            func() time.Time
}

// verb is something the helper can be asked to do.
type verb struct {
	words string // what comes after it
	run   func(h helperProgram, ctx context.Context, args []string) error
}

const oneVM = "NAME"

var verbs = map[string]verb{
	"install": {"image|kernel SHA256 <FILE", helperProgram.install},
	"create":  {"<SPEC", helperProgram.create},
	"list":    {"", helperProgram.list},
	"remove":  {oneVM, helperProgram.remove},
}

func main() {
	h := helperProgram{
		store: store.Store{Root: store.Default, Chown: os.Lchown},
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv, now: time.Now,
	}
	os.Exit(h.run(context.Background(), os.Args[1:]))
}

// run carries out one verb. A failure is one line and the exit code 1.
func (h helperProgram) run(ctx context.Context, args []string) int {
	if err := h.do(ctx, args); err != nil {
		fmt.Fprintln(h.stderr, strings.Join(strings.Fields(err.Error()), " "))
		return 1
	}
	return 0
}

func (h helperProgram) do(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("brig-helper is a part of brig, and brig calls it")
	}
	v, ok := verbs[args[0]]
	if !ok {
		return fmt.Errorf("brig-helper has no verb %q", args[0])
	}
	words := 0
	for w := range strings.FieldsSeq(v.words) {
		if !strings.HasPrefix(w, "<") {
			words++
		}
	}
	if args = args[1:]; len(args) != words {
		return fmt.Errorf("wrong number of words: it is %s", v.words)
	}
	if v.words == oneVM {
		if err := vmname.Check(args[0]); err != nil {
			return err
		}
	}
	return v.run(h, ctx, args)
}

func (h helperProgram) answer(v any) error {
	return json.NewEncoder(h.stdout).Encode(v)
}

func (h helperProgram) install(_ context.Context, args []string) error {
	return h.store.Install(store.Kind(args[0]), args[1], h.stdin, h.now())
}

func (h helperProgram) create(ctx context.Context, _ []string) error {
	c, err := spec.DecodeCreate(h.stdin)
	if err != nil {
		return err
	}
	vm, err := h.store.Create(ctx, c, h.now())
	if err != nil {
		return err
	}
	return h.answer(vm)
}

func (h helperProgram) list(context.Context, []string) error {
	vms, err := h.store.List()
	if err != nil {
		return err
	}
	return h.answer(vms)
}

func (h helperProgram) remove(_ context.Context, args []string) error {
	return h.store.Remove(args[0])
}
