package imagebuild

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Emrebener/brig/internal/config"
	"github.com/Emrebener/brig/kernel"
)

// fakeDocker puts a docker first on the PATH that notes how it was called, and
// that behaves like the real one as far as a build sees it.
func fakeDocker(t *testing.T, script string) (calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	text := "#!/bin/sh\necho \"$*\" >> " + calls + "\n" + script
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return calls
}

func TestTheBaseImageIsPackedFromTheBuild(t *testing.T) {
	fakeDocker(t, `
for last; do :; done
case "$1 $*" in
*"type=tar"*) ls -A "$last" "$last/home" >&2; test -f "$last/rootfs/usr/lib/brig/overlay-init" && echo TAR ;;
*"--load"*) ;;
run*) cat > "$BRIG_TEST_OUT" ;;
esac`)
	home, out := home(t), filepath.Join(t.TempDir(), "base.squashfs")
	t.Setenv("BRIG_TEST_OUT", out+".part")
	var c config.Config
	c.Image.Copy = []string{"~/.vimrc"}
	var log bytes.Buffer
	if err := Base(context.Background(), home, c, out, &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "TAR\n" {
		t.Errorf("the image is %q, %v", data, err)
	}
	if !strings.Contains(log.String(), ".vimrc") {
		t.Errorf("the copied file is not in the build:\n%s", log.String())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), "*"))
	if len(left) != 1 {
		t.Errorf("left over: %v", left)
	}
}

func TestAFailedBuildLeavesTheOldImage(t *testing.T) {
	fakeDocker(t, `case "$*" in *"type=tar"*) echo half; echo "it broke" >&2; exit 3 ;; run*) cat >/dev/null ;; esac`)
	dir := t.TempDir()
	out := filepath.Join(dir, "base.squashfs")
	if err := os.WriteFile(out, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if err := Base(context.Background(), home(t), config.Config{}, out, &log); err == nil {
		t.Error("the failure is not reported")
	}
	if data, _ := os.ReadFile(out); string(data) != "old" {
		t.Errorf("the old image is now %q", data)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 1 {
		t.Errorf("left over: %v", left)
	}
	if !strings.Contains(log.String(), "it broke") {
		t.Errorf("the build's own words are lost: %q", log.String())
	}
}

func TestCredentialsStopABuildBeforeItStarts(t *testing.T) {
	calls := fakeDocker(t, "")
	var c config.Config
	c.Image.Copy = []string{"~/.ssh"}
	if err := Base(context.Background(), home(t), c, filepath.Join(t.TempDir(), "x"), &bytes.Buffer{}); err == nil {
		t.Error("a build with ~/.ssh passes")
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("docker was started")
	}
}

func TestADockerfileOfYourOwn(t *testing.T) {
	fakeDocker(t, `
for last; do :; done
case "$*" in *"type=tar"*) cat "$last/Dockerfile" ;; run*) cat > "$BRIG_TEST_OUT" ;; esac`)
	dir, out := home(t), filepath.Join(t.TempDir(), "x")
	t.Setenv("BRIG_TEST_OUT", out+".part")
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	var c config.Config
	c.Image.Dockerfile = "~/Dockerfile"
	if err := Base(context.Background(), dir, c, out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(out); string(data) != "FROM mine" {
		t.Errorf("built from %q", data)
	}
}

func TestTheKernel(t *testing.T) {
	fakeDocker(t, `
for a; do case $a in type=local,dest=*) echo ELF > "${a#type=local,dest=}/vmlinux" ;; esac; done`)
	out := filepath.Join(t.TempDir(), "vmlinux")
	if err := Kernel(context.Background(), out, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(out); string(data) != "ELF\n" {
		t.Errorf("the kernel is %q", data)
	}
}

func TestABuildLeavesNothingInDockersCache(t *testing.T) {
	for what, script := range map[string]string{
		"a good one":   `for a; do case $a in type=local,dest=*) echo x > "${a#type=local,dest=}/vmlinux" ;; esac; done; case "$1" in run) cat > "$BRIG_TEST_OUT" ;; esac`,
		"a failed one": `case "$*" in *type=*) exit 1 ;; run*) cat >/dev/null ;; esac`,
	} {
		calls := fakeDocker(t, script)
		out := filepath.Join(t.TempDir(), "x")
		t.Setenv("BRIG_TEST_OUT", out+".part")
		_ = Kernel(context.Background(), out, &bytes.Buffer{})
		_ = Base(context.Background(), home(t), config.Config{}, out, &bytes.Buffer{})
		data, _ := os.ReadFile(calls)
		if n := strings.Count(string(data), "buildx prune --force --filter description~=brig-image"); n != 2 {
			t.Errorf("after %s its steps are deleted %d times in two builds:\n%s", what, n, data)
		}
		if strings.Contains(string(data), "prune --force\n") || strings.Contains(string(data), "--all") {
			t.Errorf("after %s everything is deleted:\n%s", what, data)
		}
		if strings.Count(string(data), "--no-cache") != 1 {
			t.Errorf("the base image does not start from nothing:\n%s", data)
		}
	}
}

// The mark that forget looks for has to be in every step.
func TestTheRecipesCarryTheMark(t *testing.T) {
	for _, path := range []string{"../../image/Dockerfile", "../../kernel/Dockerfile"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stages := 0
		for line := range strings.Lines(string(data)) {
			if strings.HasPrefix(line, "FROM ") {
				stages++
				if !strings.Contains(line, " AS brig-image-") {
					t.Errorf("%s: a stage without the mark: %s", path, line)
				}
			}
		}
		if stages < 2 {
			t.Errorf("%s has one stage, whose name Docker does not show", path)
		}
		if !strings.Contains(string(data), `SHELL ["/usr/bin/env", "brig-image=1", "/bin/sh", "-c"]`) {
			t.Errorf("%s: its RUN steps have no mark", path)
		}
	}
}

// A kernel that was built from another recipe is not this one.
func TestTheKernelsNameFollowsItsRecipe(t *testing.T) {
	a := kernelName(fstest.MapFS{"Dockerfile": {Data: []byte("1")}, "brig.config": {Data: []byte("2")}})
	b := kernelName(fstest.MapFS{"Dockerfile": {Data: []byte("1")}, "brig.config": {Data: []byte("3")}})
	c := kernelName(fstest.MapFS{"Dockerfile": {Data: []byte("12")}, "brig.config": {Data: []byte("")}})
	if a == b || a == c || !strings.HasPrefix(a, "vmlinux-") {
		t.Errorf("%s, %s, %s", a, b, c)
	}
	if KernelName() != kernelName(kernel.Files) {
		t.Error("the name is not that of brig's own recipe")
	}
}
