package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

const doc = `{"name":"a","vcpus":1,"memory_mib":512,"disk_mib":1024,"idle_minutes":0,"dns":"9.9.9.9",
"authorized_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJIRsj6hZBb3o6gGvT0f2mXkPSqYV1cLrVwqS9k3cQ3m",
"host_key":"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"}`

// sums of "image" and "kernel"
const (
	imageSum  = "6105d6cc76af400325e94d588ce511be5bfdbb73b437dc51eca43917d7a43e3d"
	kernelSum = "3ba7e67bf2cd8ac2d9eb5b7a40e6cba3a8d6e4a0a8d3df3ec3bb1c9b1f1ff8ee"
)

func helper(t *testing.T) (h helperProgram, call func(stdin string, args ...string) (int, string, string)) {
	t.Helper()
	h = helperProgram{
		store:  store.Store{Root: t.TempDir(), Chown: func(string, int, int) error { return nil }},
		getenv: func(k string) string { return map[string]string{"SUDO_UID": "1000"}[k] },
		now:    time.Now,
	}
	if err := h.store.Init(); err != nil {
		t.Fatal(err)
	}
	return h, func(stdin string, args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		h.stdin, h.stdout, h.stderr = strings.NewReader(stdin), &out, &errs
		code := h.run(t.Context(), args)
		return code, out.String(), errs.String()
	}
}

func TestAVMFromCreateToRemove(t *testing.T) {
	_, call := helper(t)
	for kind, text := range map[string]string{"image": "image", "kernel": "kernel"} {
		sum, err := exec.Command("sh", "-c", "printf %s "+text+" | sha256sum | cut -c1-64").Output()
		if err != nil {
			t.Fatal(err)
		}
		if code, _, errs := call(text, "install", kind, strings.TrimSpace(string(sum))); code != 0 {
			t.Fatal(errs)
		}
	}
	code, out, errs := call(doc, "create")
	var vm spec.VM
	if err := json.Unmarshal([]byte(out), &vm); code != 0 || err != nil || vm.Name != "a" || vm.UID != store.FirstUID {
		t.Fatalf("create: %d, %q, %q, %v", code, out, errs, err)
	}
	if strings.Contains(out, "PRIVATE KEY") {
		t.Error("create gives the private key back")
	}
	var list []spec.VM
	_, out, _ = call("", "list")
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].Name != "a" || list[0].DiskUsed == 0 {
		t.Errorf("list: %q, %v", out, err)
	}
	if code, _, errs := call("", "remove", "a"); code != 0 {
		t.Error(errs)
	}
	if _, out, _ := call("", "list"); strings.TrimSpace(out) != "[]" {
		t.Errorf("an empty list is %q", out)
	}
}

func TestMistakesAreOneLineAndExitCode1(t *testing.T) {
	_, call := helper(t)
	for _, args := range [][]string{
		{}, {"nope"}, {"--help"}, {"list", "a"}, {"remove"}, {"remove", "a", "b"}, {"remove", "nobody"}, {"install", "image"},
		{"install", "disk", imageSum}, {"install", "image", kernelSum}, {"create", "a"}, {"create"},
	} {
		code, out, errs := call("", args...)
		if code != 1 || out != "" || strings.Count(errs, "\n") != 1 || !strings.HasSuffix(errs, "\n") {
			t.Errorf("%v: %d, %q, %q", args, code, out, errs)
		}
	}
}

func TestABadNameGoesNowhere(t *testing.T) {
	h, call := helper(t)
	// A store that cannot even be opened shows whether it was touched.
	if err := os.RemoveAll(h.store.Root); err != nil {
		t.Fatal(err)
	}
	for name, v := range verbs {
		if v.words != "NAME" {
			continue
		}
		for _, bad := range []string{"../a", "a/b", "", "-a", "A", "a\nb", "a b", "a%n", strings.Repeat("a", 33)} {
			if code, _, errs := call("", name, bad); code != 1 || !strings.Contains(errs, "cannot be a name") {
				t.Errorf("%s %q: %d, %q", name, bad, code, errs)
			}
		}
	}
}

// The helper runs as root. What it is made of stays small enough to read.
func TestTheHelperDependsOnLittle(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{
		"github.com/Emrebener/brig/cmd/brig-helper", "github.com/Emrebener/brig/internal/fcconf", "github.com/Emrebener/brig/internal/hostsys",
		"github.com/Emrebener/brig/internal/jail", "github.com/Emrebener/brig/internal/netrules", "github.com/Emrebener/brig/internal/spec",
		"github.com/Emrebener/brig/internal/store", "github.com/Emrebener/brig/internal/vmname", "golang.org/x/sys/unix",
	}
	for _, p := range strings.Fields(string(out)) {
		if !slices.Contains(allowed, p) {
			t.Errorf("the helper depends on %s", p)
		}
	}
}
