package spec

import (
	"encoding/json"
	"strings"
	"testing"
)

const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJIRsj6hZBb3o6gGvT0f2mXkPSqYV1cLrVwqS9k3cQ3m"

func valid() Create {
	return Create{
		Name: "sketchy-repo", VCPUs: 4, MemoryMiB: 2048, DiskMiB: 20480, IdleMinutes: 15, DNS: "9.9.9.9",
		AuthorizedKey: key,
		HostKey:       "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n",
	}
}

func decode(t *testing.T, c Create) error {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCreate(strings.NewReader(string(data)))
	if err == nil && got != c {
		t.Errorf("read back %+v, want %+v", got, c)
	}
	return err
}

func TestAValidSpecIsReadBackUnchanged(t *testing.T) {
	if err := decode(t, valid()); err != nil {
		t.Fatal(err)
	}
}

func TestLimitsHoldAtTheirEdges(t *testing.T) {
	for _, tc := range []struct {
		field    string
		set      func(*Create, int)
		min, max int
	}{
		{"vcpus", func(c *Create, n int) { c.VCPUs = n }, 1, 16},
		{"memory_mib", func(c *Create, n int) { c.MemoryMiB = n }, 256, 8192},
		{"disk_mib", func(c *Create, n int) { c.DiskMiB = n }, 1024, 204800},
		{"idle_minutes", func(c *Create, n int) { c.IdleMinutes = n }, 0, 1440},
	} {
		for n, ok := range map[int]bool{tc.min - 1: false, tc.min: true, tc.max: true, tc.max + 1: false} {
			c := valid()
			tc.set(&c, n)
			err := decode(t, c)
			if (err == nil) != ok {
				t.Errorf("%s = %d: %v", tc.field, n, err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.field) {
				t.Errorf("%s = %d: the error does not name the field: %v", tc.field, n, err)
			}
		}
	}
}

func TestTextFieldsAreChecked(t *testing.T) {
	for what, set := range map[string]func(*Create){
		"a bad name":              func(c *Create) { c.Name = "../x" },
		"a tailnet DNS server":    func(c *Create) { c.DNS = "100.100.100.100" },
		"a LAN DNS server":        func(c *Create) { c.DNS = "192.168.1.1" },
		"an IPv6 DNS server":      func(c *Create) { c.DNS = "::1" },
		"a DNS name":              func(c *Create) { c.DNS = "x" },
		"no DNS server":           func(c *Create) { c.DNS = "" },
		"two keys":                func(c *Create) { c.AuthorizedKey = key + "\n" + key },
		"a key with a line break": func(c *Create) { c.AuthorizedKey = key + "\n" },
		"a key with options":      func(c *Create) { c.AuthorizedKey = `command="x" ` + key },
		"a key with a comment":    func(c *Create) { c.AuthorizedKey = key + " me@host" },
		"an RSA key":              func(c *Create) { c.AuthorizedKey = "ssh-rsa AAAAB3NzaC1yc2E" },
		"no key":                  func(c *Create) { c.AuthorizedKey = "" },
		"no host key":             func(c *Create) { c.HostKey = "" },
		"a host key of 1 KiB + 1": func(c *Create) { c.HostKey += strings.Repeat("A", 1025-len(c.HostKey)) },
		"another kind of host key": func(c *Create) {
			c.HostKey = "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n"
		},
	} {
		c := valid()
		set(&c)
		if decode(t, c) == nil {
			t.Errorf("%s passes", what)
		}
	}
}

func TestTheDocumentItselfIsStrict(t *testing.T) {
	data, _ := json.Marshal(valid())
	good := string(data)
	for what, doc := range map[string]string{
		"an unknown field":  strings.Replace(good, "{", `{"path":"/etc/passwd",`, 1),
		"a second document": good + good,
		"text after it":     good + "x",
		"no document":       "",
		"over 16 KiB":       good + strings.Repeat(" ", 16<<10),
	} {
		if _, err := DecodeCreate(strings.NewReader(doc)); err == nil {
			t.Errorf("%s passes", what)
		}
	}
}
