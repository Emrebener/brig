package helper

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Emrebener/brig/internal/spec"
	"github.com/Emrebener/brig/internal/store"
)

// fakeSudo puts a sudo first on the PATH. It notes its arguments and its input.
func fakeSudo(t *testing.T, script string) (args, input func() string) {
	t.Helper()
	dir := t.TempDir()
	text := "#!/bin/sh\necho \"$*\" >> " + dir + "/args\n" + script
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("DIR", dir)
	read := func(name string) func() string {
		return func() string {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(data))
		}
	}
	return read("args"), read("input")
}

func TestCreateSendsTheSpecAndReadsTheVM(t *testing.T) {
	args, input := fakeSudo(t, `cat > $DIR/input; echo '{"name":"a","uid":870000}'`)
	vm, err := Helper{}.Create(context.Background(), spec.Create{Name: "a", VCPUs: 2})
	if err != nil || vm.Name != "a" || vm.UID != 870000 {
		t.Errorf("%+v, %v", vm, err)
	}
	if args() != "-n /usr/local/lib/brig/brig-helper create" || !strings.Contains(input(), `"vcpus":2`) {
		t.Errorf("sudo %s < %s", args(), input())
	}
}

func TestInstallSendsTheFileAndItsChecksum(t *testing.T) {
	args, input := fakeSudo(t, `cat > $DIR/input`)
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (Helper{}).Install(context.Background(), store.Image, path); err != nil {
		t.Fatal(err)
	}
	const sum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if args() != "-n /usr/local/lib/brig/brig-helper install image "+sum || input() != "abc" {
		t.Errorf("sudo %s < %s", args(), input())
	}
}

func TestTheHelpersWordsAreTheError(t *testing.T) {
	fakeSudo(t, `echo "a: there is no such VM" >&2; exit 1`)
	if err := (Helper{}).Start(context.Background(), "a"); err == nil || err.Error() != "a: there is no such VM" {
		t.Errorf("%v", err)
	}
}

func TestWithoutSetupTheErrorSaysSo(t *testing.T) {
	for _, words := range []string{
		"sudo: a password is required", "sudo: /usr/local/lib/brig/brig-helper: command not found",
		"sudo: a terminal is required to read the password; either use ssh's -t option", "sudo: interactive authentication is required",
	} {
		fakeSudo(t, `echo "`+words+`" >&2; exit 1`)
		if _, err := (Helper{}).List(context.Background()); err == nil || !strings.Contains(err.Error(), "run brig setup") {
			t.Errorf("%q becomes %v", words, err)
		}
	}
}
