// Package doctor looks for what would keep brig from working on this computer,
// or make it less safe than it can be.
package doctor

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Emrebener/brig/internal/hostsys"
	"github.com/Emrebener/brig/internal/store"
)

// Env is the computer to look at.
type Env struct {
	Root      string // in front of every path, for tests
	Helper    string // the helper that belongs to this brig
	MemoryMiB int    // what a new VM may use
	LookPath  func(program string) (string, error)
	Call      func() error // calls the installed helper
	Buildx    func() error // calls docker buildx
	FreeDisk  func() (bytes int64, known bool)
}

// Result is what one check found.
type Result struct {
	Name   string
	OK     bool
	Warn   bool // brig works all the same
	Detail string
	Fix    string // what to do about it
}

// Checks looks at everything.
func Checks(e Env) []Result {
	return []Result{
		e.kvm(), e.rootPart(), e.programs(), e.docker(), e.userIDs(), e.fileSystem(),
		e.disk(), e.memory(), e.hostKernel(), e.nested(), e.sharedPages(),
	}
}

func (e Env) read(path string) string {
	data, _ := os.ReadFile(filepath.Join(e.Root, path))
	return strings.TrimSpace(string(data))
}

func good(name, detail string) Result { return Result{Name: name, OK: true, Detail: detail} }

func (e Env) kvm() Result {
	const name = "KVM"
	if _, err := os.Stat(filepath.Join(e.Root, "/dev/kvm")); err != nil {
		return Result{Name: name, Detail: "/dev/kvm is not there, so this computer cannot run VMs",
			Fix: "turn on virtualization (AMD-V or VT-x) in the BIOS"}
	}
	return good(name, "/dev/kvm is there")
}

func (e Env) rootPart() Result {
	const name = "root part"
	installed, err := os.ReadFile(filepath.Join(e.Root, hostsys.HelperPath))
	if err != nil {
		return Result{Name: name, Detail: "brig-helper is not installed", Fix: "run brig setup"}
	}
	if own, err := os.ReadFile(e.Helper); err == nil && !bytes.Equal(own, installed) {
		return Result{Name: name, Detail: "the installed brig-helper is not the one that came with this brig", Fix: "run brig setup"}
	}
	if err := e.Call(); err != nil {
		return Result{Name: name, Detail: "brig-helper cannot be called: " + err.Error(), Fix: "run brig setup"}
	}
	return good(name, "brig-helper is installed, and the same version as brig")
}

func (e Env) programs() Result {
	const name = "programs"
	var missing []string
	for _, p := range []struct{ program, pkg string }{
		{"pasta", "passt"}, {"nft", "nftables"}, {"ip", "iproute2"}, {"mkfs.ext4", "e2fsprogs"},
		{"ssh", "openssh"}, {"scp", "openssh"}, {"ssh-keygen", "openssh"},
	} {
		if _, err := e.LookPath(p.program); err != nil {
			missing = append(missing, fmt.Sprintf("%s (package %s)", p.program, p.pkg))
		}
	}
	if len(missing) > 0 {
		return Result{Name: name, Detail: "missing: " + strings.Join(missing, ", "), Fix: "install these packages"}
	}
	return good(name, "everything that brig runs is installed")
}

func (e Env) docker() Result {
	const name = "building images"
	if _, err := e.LookPath("docker"); err != nil {
		return Result{Name: name, Warn: true, Detail: "docker is missing, which brig build needs and VMs do not", Fix: "install docker"}
	}
	if err := e.Buildx(); err != nil {
		return Result{Name: name, Warn: true, Detail: "docker has no buildx, which brig build needs and VMs do not", Fix: "install docker-buildx"}
	}
	return good(name, "docker and its buildx are installed")
}

// disk wants room for a build and for some VMs to grow.
func (e Env) disk() Result {
	const name = "disk"
	free, known := e.FreeDisk()
	switch text := fmt.Sprintf("%.1f GB is free", float64(free)/1e9); {
	case !known:
		return good(name, "not known")
	case free < 10e9:
		return Result{Name: name, Warn: true, Detail: text + ", and one build of the image alone takes about 5 GB for a while",
			Fix: "free some space, or remove VMs that you no longer need"}
	default:
		return good(name, text)
	}
}

// userIDs makes sure that no one else has the user IDs of VMs.
func (e Env) userIDs() Result {
	const name, first, last = "user IDs", store.FirstUID, store.FirstUID + store.MaxVMs - 1
	taken := func(path, who string) Result {
		return Result{Name: name, Detail: fmt.Sprintf("%s gives %s user IDs between %d and %d, which VMs run as", path, who, first, last),
			Fix: "move that entry in " + path + " to other IDs"}
	}
	for _, path := range []string{"/etc/subuid", "/etc/subgid"} {
		for line := range strings.Lines(e.read(path)) {
			f := strings.Split(strings.TrimSpace(line), ":")
			if len(f) != 3 {
				continue
			}
			start, err1 := strconv.Atoi(f[1])
			count, err2 := strconv.Atoi(f[2])
			if err1 == nil && err2 == nil && start <= last && start+count > first {
				return taken(path, f[0])
			}
		}
	}
	for line := range strings.Lines(e.read("/etc/passwd")) {
		if f := strings.Split(line, ":"); len(f) > 2 {
			if id, err := strconv.Atoi(f[2]); err == nil && id >= first && id <= last {
				return taken("/etc/passwd", f[0])
			}
		}
	}
	return good(name, fmt.Sprintf("%d to %d are free for VMs", first, last))
}

// fileSystem looks at the options of the file system that holds the jails: a
// jail has a device file and a program in it.
func (e Env) fileSystem() Result {
	const name = "file system"
	var point, options string
	for line := range strings.Lines(e.read("/proc/self/mountinfo")) {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		at := strings.TrimSuffix(f[4], "/") + "/"
		if strings.HasPrefix(store.Default+"/", at) && len(at) >= len(point) {
			point, options = at, f[5]
		}
	}
	for _, o := range []string{"nodev", "noexec"} {
		if slices.Contains(strings.Split(options, ","), o) {
			return Result{Name: name, Detail: fmt.Sprintf("%s is mounted with %s, and a jail in %s cannot work there", point, o, store.Default),
				Fix: "mount it without " + o + ", or put another file system at " + store.Default}
		}
	}
	return good(name, "VMs can run from "+store.Default)
}

func (e Env) memory() Result {
	const name = "memory"
	for line := range strings.Lines(e.read("/proc/meminfo")) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "MemAvailable:" {
			continue
		}
		kib, _ := strconv.Atoi(f[1])
		if kib/1024 < e.MemoryMiB {
			return Result{Name: name, Warn: true, Detail: fmt.Sprintf("%d MB is available, and a new VM may use %d MB", kib/1024, e.MemoryMiB),
				Fix: "close something before you start a VM, or give VMs less with memory: in the config"}
		}
		return good(name, fmt.Sprintf("%d MB is available", kib/1024))
	}
	return good(name, "not known")
}

// Firecracker is tested on these host kernels.
var tested = []string{"5.10", "6.1", "6.18"}

func (e Env) hostKernel() Result {
	const name = "host kernel"
	release := e.read("/proc/sys/kernel/osrelease")
	for _, v := range tested {
		if strings.HasPrefix(release, v+".") {
			return good(name, release+" is one that Firecracker is tested on")
		}
	}
	return Result{Name: name, Warn: true,
		Detail: fmt.Sprintf("Firecracker is tested on the kernels %s, and this is %s", strings.Join(tested, ", "), release),
		Fix:    "nothing, if VMs run well; else try a kernel of the 6.18 series"}
}

func (e Env) nested() Result {
	const name = "nested virtualization"
	for _, module := range []string{"kvm_amd", "kvm_intel"} {
		if v := e.read("/sys/module/" + module + "/parameters/nested"); v == "1" || v == "Y" {
			return Result{Name: name, Warn: true,
				Detail: "KVM offers it, which gives a guest more of the host's kernel to attack; brig hides it from guests",
				Fix:    fmt.Sprintf("if you run no VMs inside VMs, put \"options %s nested=0\" in /etc/modprobe.d/kvm.conf and restart", module)}
		}
	}
	return good(name, "off")
}

func (e Env) sharedPages() Result {
	const name = "shared memory pages"
	if e.read("/sys/kernel/mm/ksm/run") == "1" {
		return Result{Name: name, Warn: true, Detail: "the kernel merges equal memory pages (KSM), from which one VM can learn what another holds",
			Fix: "echo 0 | sudo tee /sys/kernel/mm/ksm/run"}
	}
	return good(name, "off")
}
