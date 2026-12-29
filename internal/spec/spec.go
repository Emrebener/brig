// Package spec is what brig and brig-helper say to each other. The helper runs
// as root, so everything it is told is checked here, by the helper itself.
package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/Emrebener/brig/internal/netrules"
	"github.com/Emrebener/brig/internal/vmname"
)

const (
	maxDocument = 16 << 10
	maxHostKey  = 1 << 10
)

// Create asks for a new VM.
type Create struct {
	Name          string `json:"name"`
	VCPUs         int    `json:"vcpus"`
	MemoryMiB     int    `json:"memory_mib"`
	DiskMiB       int    `json:"disk_mib"`
	IdleMinutes   int    `json:"idle_minutes"`       // 0 is never
	DNS           string `json:"dns"`                // a public IPv4 address
	AuthorizedKey string `json:"authorized_key"`     // who may log in
	HostKey       string `json:"host_key,omitempty"` // the guest's own private key
}

// VM is a VM as the helper knows it.
type VM struct {
	Create
	UID     int       `json:"uid"`    // also its group ID
	Image   string    `json:"image"`  // SHA-256
	Kernel  string    `json:"kernel"` // SHA-256
	Created time.Time `json:"created"`

	// Only in the helper's list.
	Running    bool  `json:"running,omitempty"`
	MemoryUsed int64 `json:"memory_used,omitempty"` // bytes
	DiskUsed   int64 `json:"disk_used,omitempty"`   // bytes taken on the host
	// OnNewestImage is false if a newer image is there than the VM's.
	OnNewestImage bool `json:"on_newest_image,omitempty"`
	// Damaged is true if the record cannot be read. Only the name and the user
	// are known then, and the VM can only be removed.
	Damaged bool `json:"damaged,omitempty"`
}

// DecodeCreate reads one Create and checks it. Anything besides that one
// document is an error.
func DecodeCreate(r io.Reader) (Create, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxDocument+1))
	if err != nil {
		return Create{}, err
	}
	if len(data) > maxDocument {
		return Create{}, fmt.Errorf("the spec is over %d bytes", maxDocument)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var c Create
	if err := dec.Decode(&c); err != nil {
		return Create{}, fmt.Errorf("the spec cannot be read: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Create{}, errors.New("the spec has something after its end")
	}
	if err := c.check(); err != nil {
		return Create{}, err
	}
	return c, nil
}

var (
	keyLine = regexp.MustCompile(`\Assh-ed25519 [A-Za-z0-9+/]{68}\z`)
	hostKey = regexp.MustCompile(`\A-----BEGIN OPENSSH PRIVATE KEY-----\n[A-Za-z0-9+/=\n]+\n-----END OPENSSH PRIVATE KEY-----\n\z`)
)

func (c Create) check() error {
	if err := vmname.Check(c.Name); err != nil {
		return err
	}
	for _, f := range []struct {
		name        string
		n, min, max int
	}{
		{"vcpus", c.VCPUs, 1, 16},
		{"memory_mib", c.MemoryMiB, 256, 8192},
		{"disk_mib", c.DiskMiB, 1024, 204800},
		{"idle_minutes", c.IdleMinutes, 0, 1440},
	} {
		if f.n < f.min || f.n > f.max {
			return fmt.Errorf("%s is %d: use %d to %d", f.name, f.n, f.min, f.max)
		}
	}
	if dns, err := netip.ParseAddr(c.DNS); err != nil || !dns.Is4() || netrules.IsBlocked(dns) {
		return fmt.Errorf("dns is %q: use a public IPv4 address, such as 9.9.9.9", c.DNS)
	}
	if !keyLine.MatchString(c.AuthorizedKey) {
		return errors.New("authorized_key is not one plain ssh-ed25519 key")
	}
	if len(c.HostKey) > maxHostKey || !hostKey.MatchString(c.HostKey) {
		return errors.New("host_key is not an OpenSSH private key")
	}
	return nil
}
