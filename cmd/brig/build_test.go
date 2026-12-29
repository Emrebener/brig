package main

import (
	"strings"
	"testing"

	"github.com/Emrebener/brig/internal/spec"
)

func TestBuildTakesNoOtherWords(t *testing.T) {
	for _, args := range [][]string{{"build", "x"}, {"build", "--nope"}} {
		if code, _, errs := runForTest(args...); code != 2 || !strings.Contains(errs, "brig build") {
			t.Errorf("%v: %d, %q", args, code, errs)
		}
	}
	if code, out, _ := runForTest("build", "--help"); code != 0 || !strings.Contains(out, "--kernel") {
		t.Errorf("--help: %d, %q", code, out)
	}
}

func TestAMistakeInTheConfigStopsABuild(t *testing.T) {
	home := t.TempDir()
	write(t, home+"/.config/brig/config.yaml", "memroy: 2G\n")
	code, _, errs := runWith(map[string]string{"HOME": home}, "build")
	if code != 1 || !strings.Contains(errs, "memroy") {
		t.Errorf("%d, %q", code, errs)
	}
}

func TestVMsOnAnOlderImageAreNamed(t *testing.T) {
	vm := func(name string, newest bool) spec.VM {
		return spec.VM{Create: spec.Create{Name: name}, OnNewestImage: newest}
	}
	var out strings.Builder
	if err := sayWhoKeepsOldImages(&out, []spec.VM{vm("a", false), vm("b", true), vm("c", false)}); err != nil || !strings.Contains(out.String(), ": a, c.") {
		t.Errorf("%q, %v", out.String(), err)
	}
	out.Reset()
	if err := sayWhoKeepsOldImages(&out, []spec.VM{vm("b", true)}); err != nil || out.Len() > 0 {
		t.Errorf("%q, %v", out.String(), err)
	}
}
