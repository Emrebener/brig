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
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Emrebener/brig/internal/fcconf"
	"github.com/Emrebener/brig/internal/hostsys"
	"github.com/Emrebener/brig/internal/jail"
	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
	"github.com/Emrebener/brig/internal/vmname"
)

// helperProgram is a run of the helper, with what it has of the world.
type helperProgram struct {
	store          store.Store
	sys            hostsys.System
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string
	stdoutFD       int
	now            func() time.Time
}

// verb is something the helper can be asked to do.
type verb struct {
	words    string // what comes after it
	internal bool   // for systemd only
	run      func(h helperProgram, ctx context.Context, args []string) error
}

const oneVM = "NAME"

var verbs = map[string]verb{
	"setup":   {"<ARCHIVE", false, helperProgram.setup},
	"install": {"image|kernel SHA256 <FILE", false, helperProgram.install},
	"create":  {"<SPEC", false, helperProgram.create},
	"list":    {"", false, helperProgram.list},
	"start":   {oneVM, false, helperProgram.start},
	"connect": {oneVM, false, helperProgram.connect},
	"stop":    {oneVM, false, helperProgram.stop},
	"remove":  {oneVM, false, helperProgram.remove},

	"net-up":   {oneVM, true, helperProgram.netUp},
	"net-down": {oneVM, true, helperProgram.netDown},
	"run":      {oneVM, true, helperProgram.become},
	"shutdown": {oneVM, true, helperProgram.shutdown},
	"clean":    {oneVM, true, helperProgram.clean},
}

func main() {
	h := helperProgram{
		store: store.Store{Root: store.Default, Chown: os.Lchown},
		sys:   hostsys.System{Run: hostsys.Exec},
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, stdoutFD: int(os.Stdout.Fd()),
		getenv: os.Getenv, now: time.Now,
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
	if v.internal && h.getenv("SUDO_UID") != "" {
		return fmt.Errorf("only systemd calls brig-helper %s", args[0])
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
	if err := h.store.Install(store.Kind(args[0]), args[1], h.stdin, h.now()); err != nil {
		return err
	}
	_, err := h.store.Collect() // what this one replaces, unless a VM uses it
	return err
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

// list also asks systemd which of the VMs run.
func (h helperProgram) list(ctx context.Context, _ []string) error {
	vms, err := h.store.List()
	if err != nil {
		return err
	}
	if err := h.sys.Usage(ctx, vms); err != nil {
		return err
	}
	newest, err := h.store.Newest(store.Image)
	if err != nil && !errors.Is(err, store.ErrNotBuilt) {
		return err
	}
	for i := range vms {
		vms[i].OnNewestImage = vms[i].Image == newest
	}
	return h.answer(vms)
}

// setup installs brig's root part, this program included, for the user who
// called sudo.
func (h helperProgram) setup(ctx context.Context, _ []string) error {
	return h.sys.Setup(ctx, h.store, h.getenv("SUDO_USER"), "/proc/self/exe", h.stdin)
}

func (h helperProgram) start(ctx context.Context, args []string) error {
	return h.store.Use(args[0], func(vm spec.VM) error { return h.sys.Start(ctx, vm) })
}

func (h helperProgram) stop(ctx context.Context, args []string) error {
	if _, err := h.store.Get(args[0]); err != nil {
		return err
	}
	return h.sys.Stop(ctx, args[0])
}

func (h helperProgram) remove(ctx context.Context, args []string) error {
	if err := h.store.Remove(args[0], func() error {
		if err := h.sys.Stop(ctx, args[0]); err != nil {
			return err
		}
		if err := h.sys.Forget(ctx, args[0]); err != nil {
			return err
		}
		// A crash of the computer leaves the jail, with a link to the disk in it.
		return jail.Clean(h.store, args[0])
	}); err != nil {
		return err
	}
	_, err := h.store.Collect() // its image, if it was the last to use it
	return err
}

const sshPort = 22

// connect gives its caller a connection to the guest's SSH server, through the
// socket that is its standard output, and ends. That is what ssh expects of a
// ProxyCommand with ProxyUseFdpass. So no root process stays between the two,
// and the socket in the jail is open to nobody else.
func (h helperProgram) connect(_ context.Context, args []string) error {
	c, err := jail.Dial(h.store, args[0], fcconf.VSock)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := jail.Handshake(c, sshPort); err != nil {
		return err
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var sent error
	if err := raw.Control(func(fd uintptr) {
		sent = unix.Sendmsg(h.stdoutFD, []byte{0}, unix.UnixRights(int(fd)), nil, 0)
	}); err != nil {
		return err
	}
	return sent
}

// The verbs below are the steps of the two units in internal/hostsys/files.

func (h helperProgram) netUp(ctx context.Context, args []string) error {
	vm, err := h.store.Get(args[0])
	if err != nil {
		return err
	}
	pasta, err := strconv.Atoi(h.getenv("MAINPID"))
	if err != nil {
		return errors.New("systemd has not said which process pasta is")
	}
	return h.sys.NetUp(ctx, vm, pasta)
}

func (h helperProgram) netDown(_ context.Context, args []string) error {
	return hostsys.NetDown(args[0])
}

// become turns this process into the jailer, which turns into Firecracker.
func (h helperProgram) become(_ context.Context, args []string) error {
	vm, err := h.store.Get(args[0])
	if err != nil {
		return err
	}
	if err := jail.Prepare(h.store, vm); err != nil {
		return err
	}
	path, argv := jail.Command(h.store, vm)
	return fmt.Errorf("cannot start the jailer: %w", unix.Exec(path, argv, nil))
}

// shutdownLimit is below the TimeoutStopSec of the unit.
const shutdownLimit = 20 * time.Second

func (h helperProgram) shutdown(_ context.Context, args []string) error {
	return jail.Shutdown(h.store, args[0], shutdownLimit)
}

func (h helperProgram) clean(_ context.Context, args []string) error {
	return jail.Clean(h.store, args[0])
}
