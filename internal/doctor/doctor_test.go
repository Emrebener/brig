package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// healthy is a computer on which nothing is wrong.
func healthy(t *testing.T) Env {
	t.Helper()
	root := t.TempDir()
	for path, text := range map[string]string{
		"dev/kvm": "", "etc/subuid": "someone:100000:65536\n", "etc/subgid": "someone:100000:65536\n",
		"etc/passwd":                           "root:x:0:0::/root:/bin/bash\nnobody:x:65534:65534::/:/usr/bin/nologin\n",
		"proc/self/mountinfo":                  "30 1 254:0 / / rw,noatime shared:1 - ext4 /dev/mapper/luks rw\n31 30 0:5 / /dev rw,nosuid shared:2 - devtmpfs dev rw\n",
		"proc/meminfo":                         "MemTotal: 15000000 kB\nMemAvailable: 6000000 kB\n",
		"proc/sys/kernel/osrelease":            "6.18.71-arch1-1\n",
		"sys/module/kvm_amd/parameters/nested": "0\n",
		"sys/kernel/mm/ksm/run":                "0\n",
		"usr/local/lib/brig/brig-helper":       "the helper",
		"home/bin/brig-helper":                 "the helper",
	} {
		put(t, root, path, text)
	}
	return Env{
		Root: root, Helper: filepath.Join(root, "home/bin/brig-helper"), MemoryMiB: 2048,
		LookPath: func(string) (string, error) { return "/usr/bin/x", nil },
		Call:     func() error { return nil },
		Buildx:   func() error { return nil },
		FreeDisk: func() (int64, bool) { return 50e9, true },
	}
}

func put(t *testing.T, root, path, text string) {
	t.Helper()
	path = filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func bad(list []Result) (names []string) {
	for _, r := range list {
		if !r.OK {
			mark := "FAIL "
			if r.Warn {
				mark = "warn "
			}
			names = append(names, mark+r.Name)
		}
	}
	return names
}

func TestNothingIsWrongWithAHealthyComputer(t *testing.T) {
	list := Checks(healthy(t))
	if len(list) < 8 || len(bad(list)) > 0 {
		t.Errorf("%d checks, bad: %v", len(list), bad(list))
	}
}

func TestEachThingThatCanBeWrongIsNoticed(t *testing.T) {
	for what, tc := range map[string]struct {
		breakIt func(*testing.T, *Env)
		want    string
		fix     string
	}{
		"no KVM":                 {func(t *testing.T, e *Env) { _ = os.Remove(e.Root + "/dev/kvm") }, "FAIL KVM", "BIOS"},
		"no helper":              {func(t *testing.T, e *Env) { _ = os.Remove(e.Root + "/usr/local/lib/brig/brig-helper") }, "FAIL root part", "brig setup"},
		"an old helper":          {func(t *testing.T, e *Env) { put(t, e.Root, "usr/local/lib/brig/brig-helper", "old") }, "FAIL root part", "brig setup"},
		"a helper not for you":   {func(t *testing.T, e *Env) { e.Call = func() error { return os.ErrPermission } }, "FAIL root part", "brig setup"},
		"no pasta":               {func(t *testing.T, e *Env) { missing(e, "pasta") }, "FAIL programs", "passt"},
		"no docker":              {func(t *testing.T, e *Env) { missing(e, "docker") }, "warn building images", "docker"},
		"docker without buildx":  {func(t *testing.T, e *Env) { e.Buildx = func() error { return os.ErrNotExist } }, "warn building images", "docker-buildx"},
		"a full disk":            {func(t *testing.T, e *Env) { e.FreeDisk = func() (int64, bool) { return 3e9, true } }, "warn disk", "3.0 GB"},
		"user IDs in subuid":     {func(t *testing.T, e *Env) { put(t, e.Root, "etc/subuid", "a:869000:1001\n") }, "FAIL user IDs", "subuid"},
		"group IDs in subgid":    {func(t *testing.T, e *Env) { put(t, e.Root, "etc/subgid", "a:870999:65536\n") }, "FAIL user IDs", "subgid"},
		"a user with such an ID": {func(t *testing.T, e *Env) { put(t, e.Root, "etc/passwd", "x:x:870500:1::/:/bin/sh\n") }, "FAIL user IDs", "passwd"},
		"a file system without devices": {func(t *testing.T, e *Env) {
			put(t, e.Root, "proc/self/mountinfo", "30 1 254:0 / / rw - ext4 x rw\n32 30 254:1 / /var rw,nodev,noatime shared:3 - ext4 y rw\n")
		}, "FAIL file system", "nodev"},
		"one without programs": {func(t *testing.T, e *Env) {
			put(t, e.Root, "proc/self/mountinfo", "30 1 254:0 / / rw - ext4 x rw\n32 30 254:1 / /var/lib/brig rw,noexec - ext4 y rw\n")
		}, "FAIL file system", "noexec"},
		"little memory":          {func(t *testing.T, e *Env) { put(t, e.Root, "proc/meminfo", "MemAvailable: 1000000 kB\n") }, "warn memory", "close"},
		"an untested kernel":     {func(t *testing.T, e *Env) { put(t, e.Root, "proc/sys/kernel/osrelease", "7.3.11-arch1-2\n") }, "warn host kernel", "6.18"},
		"a kernel like a tested": {func(t *testing.T, e *Env) { put(t, e.Root, "proc/sys/kernel/osrelease", "6.180.1\n") }, "warn host kernel", "6.18"},
		"nested virtualization":  {func(t *testing.T, e *Env) { put(t, e.Root, "sys/module/kvm_amd/parameters/nested", "1\n") }, "warn nested virtualization", "kvm_amd nested=0"},
		"the same on Intel":      {func(t *testing.T, e *Env) { put(t, e.Root, "sys/module/kvm_intel/parameters/nested", "Y\n") }, "warn nested virtualization", "kvm_intel nested=0"},
		"shared pages":           {func(t *testing.T, e *Env) { put(t, e.Root, "sys/kernel/mm/ksm/run", "1\n") }, "warn shared memory pages", "ksm"},
	} {
		env := healthy(t)
		tc.breakIt(t, &env)
		list := Checks(env)
		if got := strings.Join(bad(list), ", "); got != tc.want {
			t.Errorf("%s: %q, want %q", what, got, tc.want)
			continue
		}
		for _, r := range list {
			if !r.OK && !strings.Contains(r.Detail+" "+r.Fix, tc.fix) {
				t.Errorf("%s: %q, %q does not mention %q", what, r.Detail, r.Fix, tc.fix)
			}
			if !r.OK && r.Fix == "" {
				t.Errorf("%s: nothing says what to do", what)
			}
		}
	}
}

func missing(e *Env, program string) {
	e.LookPath = func(name string) (string, error) {
		if name == program {
			return "", os.ErrNotExist
		}
		return "/usr/bin/" + name, nil
	}
}
