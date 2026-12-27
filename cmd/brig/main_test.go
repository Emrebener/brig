package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func runForTest(args ...string) (code int, stdout, stderr string) {
	var out, errs bytes.Buffer
	code = run(context.Background(), args, system{stdout: &out, stderr: &errs, getenv: func(string) string { return "" }})
	return code, out.String(), errs.String()
}

func TestHelpGoesToStdout(t *testing.T) {
	for _, arg := range []string{"help", "--help", "-h"} {
		code, out, errs := runForTest(arg)
		if code != 0 || !strings.HasPrefix(out, "usage:") || errs != "" {
			t.Errorf("brig %s: %d, %q, %q", arg, code, out, errs)
		}
	}
}

func TestVersion(t *testing.T) {
	if code, out, _ := runForTest("version"); code != 0 || out != "brig "+version+"\n" {
		t.Errorf("%d, %q", code, out)
	}
}

func TestNoCommandShowsTheUsageAsAnError(t *testing.T) {
	if code, out, errs := runForTest(); code != 2 || out != "" || !strings.HasPrefix(errs, "usage:") {
		t.Errorf("%d, %q, %q", code, out, errs)
	}
}

func TestAnUnknownCommandIsNamed(t *testing.T) {
	code, _, errs := runForTest("entre")
	if code != 2 || !strings.Contains(errs, `"entre"`) || !strings.Contains(errs, "brig help") {
		t.Errorf("%d, %q", code, errs)
	}
}
