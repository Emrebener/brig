package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupRunsTheHelperThatCameWithBrig(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/bin/brig", "x")
	write(t, dir+"/bin/brig-helper", "x")
	write(t, dir+"/.cache/brig/"+archiveName, "archive")
	write(t, dir+"/bin/sudo", "#!/bin/sh\necho \"$*\" > "+dir+"/args; cat > "+dir+"/input\n")
	if err := os.Chmod(dir+"/bin/sudo", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+"/bin:"+os.Getenv("PATH"))
	oldSum, oldSelf := archiveSum, executable
	archiveSum = "ce50d4d3edd3f2dcef4a1c3a1a8a2fc3b9f4f3d8cd1a3a7ddfe4ad8a0ff0a5d0"
	executable = func() (string, error) { return dir + "/bin/brig", nil }
	t.Cleanup(func() { archiveSum, executable = oldSum, oldSelf })

	// The cached archive is not the right one, and the address leads nowhere.
	oldURL := archiveURL
	archiveURL = "http://127.0.0.1:1/x"
	t.Cleanup(func() { archiveURL = oldURL })
	if code, _, errs := runWith(map[string]string{"HOME": dir}, "setup"); code != 1 || !strings.Contains(errs, "download") {
		t.Errorf("with a wrong archive: %d, %q", code, errs)
	}
	if _, err := os.Stat(dir + "/args"); err == nil {
		t.Error("sudo ran without the right archive")
	}

	write(t, dir+"/.cache/brig/"+archiveName, "archive")
	archiveSum = sumOf(t, dir+"/.cache/brig/"+archiveName)
	code, out, errs := runWith(map[string]string{"HOME": dir}, "setup")
	if code != 0 {
		t.Fatal(errs)
	}
	args, _ := os.ReadFile(dir + "/args")
	input, _ := os.ReadFile(dir + "/input")
	if strings.TrimSpace(string(args)) != filepath.Join(dir, "bin/brig-helper")+" setup" || string(input) != "archive" {
		t.Errorf("sudo %s < %s", args, input)
	}
	for _, path := range []string{"/usr/local/lib/brig/brig-helper", "/etc/sudoers.d/brig", "/etc/systemd/system/brig-vm@.service", "/var/lib/brig"} {
		if !strings.Contains(out, path) {
			t.Errorf("it does not say that it installs %s:\n%s", path, out)
		}
	}
}
