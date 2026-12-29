package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// These tests run the guest's own scripts, with sh and in a temporary folder.

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func versions(t *testing.T, home string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, ".local/share/claude/versions"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestOldClaudeVersionsAreDeleted(t *testing.T) {
	all := []string{"2.1.356", "2.1.357", "2.1.358"}
	for _, tc := range []struct {
		what, link string
		want       []string
	}{
		{"the link leads to the newest", ".local/share/claude/versions/2.1.358", []string{"2.1.358"}},
		{"the link leads to an older one", ".local/share/claude/versions/2.1.356", []string{"2.1.356"}},
		{"the link is broken", ".local/share/claude/versions/2.1.359", all},
		{"the link leads elsewhere", "elsewhere/claude", all},
		{"there is no link", "", all},
	} {
		home := t.TempDir()
		for _, v := range all {
			write(t, filepath.Join(home, ".local/share/claude/versions", v), v, 0o755)
		}
		write(t, filepath.Join(home, "elsewhere/claude"), "x", 0o755)
		write(t, filepath.Join(home, ".local/bin/other"), "x", 0o755)
		if tc.link != "" {
			if err := os.Symlink(filepath.Join(home, tc.link), filepath.Join(home, ".local/bin/claude")); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("sh", "rootfs/usr/lib/brig/prune-claude")
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("%s: %v, %s", tc.what, err, out)
		}
		if got := versions(t, home); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v is left, want %v", tc.what, got, tc.want)
		}
	}
}

func TestWithoutClaudeThereIsNothingToDelete(t *testing.T) {
	cmd := exec.Command("sh", "rootfs/usr/lib/brig/prune-claude")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		t.Errorf("%v, %s", err, out)
	}
}

// guest is a guest whose sessions, tmux and kernel are files.
type guest struct{ dir string }

func newGuest(t *testing.T, limit string) guest {
	t.Helper()
	g := guest{t.TempDir()}
	write(t, g.dir+"/bin/loginctl", "#!/bin/sh\ncat "+g.dir+"/sessions\n", 0o755)
	write(t, g.dir+"/bin/pgrep", "#!/bin/sh\ntest -e "+g.dir+"/tmux\n", 0o755)
	write(t, g.dir+"/bin/systemctl", "#!/bin/sh\necho \"$*\" >> "+g.dir+"/calls\n", 0o755)
	write(t, g.dir+"/bin/sync", "#!/bin/sh\necho sync >> "+g.dir+"/calls\n", 0o755)
	write(t, g.dir+"/cmdline", "console=ttyS0 brig.idle="+limit+" quiet\n", 0o644)
	write(t, g.dir+"/sessions", "", 0o644)
	write(t, g.dir+"/calls", "", 0o644)
	write(t, g.dir+"/drop", "", 0o644)
	return g
}

// minutes runs the timer's script n times and returns what it did.
func (g guest) minutes(t *testing.T, n int) string {
	t.Helper()
	write(t, g.dir+"/calls", "", 0o644)
	for range n {
		cmd := exec.Command("sh", "rootfs/usr/lib/brig/idle")
		cmd.Env = []string{
			"PATH=" + g.dir + "/bin:" + os.Getenv("PATH"),
			"BRIG_CMDLINE=" + g.dir + "/cmdline", "BRIG_STATE=" + g.dir + "/idle", "BRIG_DROP=" + g.dir + "/drop",
		}
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("%v, %s", err, out)
		}
	}
	calls, err := os.ReadFile(g.dir + "/calls")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(calls)), " ")
}

func TestAnIdleVMStopsAtItsLimit(t *testing.T) {
	g := newGuest(t, "15")
	if got := g.minutes(t, 14); strings.Contains(got, "reboot") {
		t.Errorf("it stops before its time: %q", got)
	}
	if got := g.minutes(t, 1); got != "reboot" {
		t.Errorf("after 15 minutes: %q", got)
	}
}

func TestWorkStartsTheCountAgain(t *testing.T) {
	for what, file := range map[string]string{"a session": "sessions", "tmux": "tmux"} {
		g := newGuest(t, "3")
		g.minutes(t, 2)
		write(t, filepath.Join(g.dir, file), "1 1000 dev - 900 user - no -\n", 0o644)
		if got := g.minutes(t, 10); got != "" {
			t.Errorf("with %s open: %q", what, got)
		}
		if err := os.Remove(filepath.Join(g.dir, file)); err != nil {
			t.Fatal(err)
		}
		if file == "sessions" {
			write(t, filepath.Join(g.dir, file), "", 0o644)
		}
		if got := g.minutes(t, 2); strings.Contains(got, "reboot") {
			t.Errorf("after %s the count does not start again: %q", what, got)
		}
		if got := g.minutes(t, 1); got != "reboot" {
			t.Errorf("3 minutes after %s: %q", what, got)
		}
	}
}

func TestAServiceManagerIsNotASession(t *testing.T) {
	g := newGuest(t, "2")
	write(t, g.dir+"/sessions", "2 1000 dev - 901 manager - no -\n", 0o644)
	if got := g.minutes(t, 2); got != "sync reboot" {
		t.Errorf("with only a service manager: %q", got)
	}
}

func TestTheCacheIsDroppedOnceAfterWork(t *testing.T) {
	g := newGuest(t, "15")
	if got := g.minutes(t, 1); got != "sync" {
		t.Errorf("in the first idle minute: %q", got)
	}
	if data, _ := os.ReadFile(g.dir + "/drop"); strings.TrimSpace(string(data)) != "3" {
		t.Errorf("drop_caches got %q", data)
	}
	if got := g.minutes(t, 5); got != "" {
		t.Errorf("in the minutes after it: %q", got)
	}
}

func TestZeroMeansNever(t *testing.T) {
	g := newGuest(t, "0")
	if got := g.minutes(t, 30); got != "sync" {
		t.Errorf("with brig.idle=0: %q; want only the cache dropped", got)
	}
}
