// Package fcconf writes the config file that Firecracker starts a VM from.
package fcconf

import (
	"encoding/json"
	"fmt"

	"github.com/Emrebener/brig/internal/netrules"
)

// The files of a VM, seen from the root folder of its jail.
const (
	Kernel  = "vmlinux"
	Base    = "base.squashfs"
	Disk    = "disk.ext4"
	VSock   = "run/v.sock"
	APISock = "run/api.sock"
)

type config struct {
	Boot    boot      `json:"boot-source"`
	Drives  []drive   `json:"drives"`
	Machine machine   `json:"machine-config"`
	CPU     cpu       `json:"cpu-config"`
	Balloon balloon   `json:"balloon"`
	Network []network `json:"network-interfaces"`
	VSock   vsock     `json:"vsock"`
}

type boot struct {
	Kernel string `json:"kernel_image_path"`
	Args   string `json:"boot_args"`
}

type drive struct {
	ID       string `json:"drive_id"`
	Path     string `json:"path_on_host"`
	Root     bool   `json:"is_root_device"`
	ReadOnly bool   `json:"is_read_only"`
	Cache    string `json:"cache_type,omitempty"`
	Discard  bool   `json:"discard,omitempty"`
	Engine   string `json:"io_engine,omitempty"`
}

type machine struct {
	VCPUs     int `json:"vcpu_count"`
	MemoryMiB int `json:"mem_size_mib"`
}

type cpu struct {
	CPUID []leaf `json:"cpuid_modifiers"`
}

type leaf struct {
	Leaf      string     `json:"leaf"`
	Subleaf   string     `json:"subleaf"`
	Flags     int        `json:"flags"`
	Modifiers []register `json:"modifiers"`
}

type register struct {
	Name   string `json:"register"`
	Bitmap string `json:"bitmap"`
}

type balloon struct {
	AmountMiB int  `json:"amount_mib"`
	Deflate   bool `json:"deflate_on_oom"`
	Stats     int  `json:"stats_polling_interval_s"`
	Hinting   bool `json:"free_page_hinting"`
	Reporting bool `json:"free_page_reporting"`
}

type network struct {
	ID  string `json:"iface_id"`
	Tap string `json:"host_dev_name"`
}

type vsock struct {
	CID  int    `json:"guest_cid"`
	Path string `json:"uds_path"`
}

// Config is the config file of a VM. All else about it is the same for every
// VM, down to the names of its files.
func Config(vcpus, memoryMiB, idleMinutes int) ([]byte, error) {
	return json.MarshalIndent(config{
		Boot: boot{
			Kernel: Kernel,
			// reboot=k makes a reboot end Firecracker: a guest cannot power
			// itself off on x86.
			Args: fmt.Sprintf("console=ttyS0 reboot=k panic=1 quiet net.ifnames=0 init=/usr/lib/brig/overlay-init"+
				" ip=%s::10.200.0.1:255.255.255.252::eth0:off brig.idle=%d", netrules.GuestAddr, idleMinutes),
		},
		Drives: []drive{
			{ID: "base", Path: Base, Root: true, ReadOnly: true},
			// Writeback passes the guest's flushes on. The default ignores them,
			// and a host crash could then damage a disk that is meant to last.
			// Discard gives the space of deleted files back.
			{ID: "disk", Path: Disk, Cache: "Writeback", Discard: true, Engine: "Sync"},
		},
		Machine: machine{VCPUs: vcpus, MemoryMiB: memoryMiB},
		// Hide AMD's virtualization (SVM, bit 2). Firecracker 1.19 shows it to
		// guests when the host's KVM allows nested virtualization.
		CPU: cpu{CPUID: []leaf{{
			Leaf: "0x80000001", Subleaf: "0x0",
			Modifiers: []register{{Name: "ecx", Bitmap: "0b0xx"}},
		}}},
		// An empty balloon, only for its reports of free memory, which goes back
		// to the host.
		Balloon: balloon{Deflate: true, Reporting: true},
		Network: []network{{ID: "eth0", Tap: netrules.TapName}},
		VSock:   vsock{CID: 3, Path: VSock},
	}, "", "  ")
}
