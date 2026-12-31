package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// typing runs a command at a terminal at which input is typed.
func (w world) typing(input string, args ...string) (int, string, string) {
	var out, errs bytes.Buffer
	code := run(context.Background(), args, system{
		stdin: strings.NewReader(input), stdout: &out, stderr: &errs, terminal: true, getenv: func(k string) string { return w.env[k] },
	})
	return code, out.String(), errs.String()
}

func (w world) entered(t *testing.T, name string, ago time.Duration) {
	t.Helper()
	write(t, w.home+"/.local/share/brig/vms/"+name+"/entered", time.Now().Add(-ago).Format(time.RFC3339)+"\n")
}

func TestListShowsTheLastEnteredFirst(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"never","disk_used":5000000},{"name":"old-thing","disk_used":1234000000},
		{"name":"sketchy-repo","running":true,"memory_used":410200000,"disk_used":180000000}]`)
	w.entered(t, "sketchy-repo", 5*time.Second)
	w.entered(t, "old-thing", 12*24*time.Hour+time.Hour)
	code, out, errs := w.run("ls")
	want := `NAME          STATE    MEMORY  DISK    LAST ENTERED
sketchy-repo  running  410 MB  180 MB  just now
old-thing     stopped  -       1.2 GB  12 days ago
never         stopped  -       5 MB    never
`
	if code != 0 || out != want {
		t.Errorf("%d, %q\n%s\nwant\n%s", code, errs, out, want)
	}
}

func TestListForPrograms(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","running":true,"memory_used":1,"disk_used":2,"memory_mib":2048}]`)
	w.entered(t, "a", time.Hour)
	_, out, _ := w.run("ls", "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 || got[0]["name"] != "a" || got[0]["running"] != true || got[0]["last_entered"] == nil {
		t.Errorf("%s, %v", out, err)
	}
	if strings.Contains(out, "key") {
		t.Errorf("it shows keys: %s", out)
	}
	write(t, w.home+"/vms", `[]`)
	if _, out, _ := w.run("ls", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("without VMs: %q", out)
	}
	if _, out, _ := w.run("ls"); out != "No VMs yet. Make one: brig new URL\n" {
		t.Errorf("without VMs: %q", out)
	}
}

func TestHowLongAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Hour: "just now", 59 * time.Second: "just now", time.Minute: "1 minute ago", 59 * time.Minute: "59 minutes ago",
		time.Hour: "1 hour ago", 47 * time.Hour: "47 hours ago", 48 * time.Hour: "2 days ago", 800 * 24 * time.Hour: "800 days ago",
	} {
		if got := ago(d); got != want {
			t.Errorf("%v is %q, want %q", d, got, want)
		}
	}
}

func TestStop(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a","running":true},{"name":"b"}]`)
	if code, out, _ := w.run("stop", "a"); code != 0 || out != "Stopped a.\n" {
		t.Errorf("%d, %q", code, out)
	}
	if code, out, _ := w.run("stop", "b"); code != 0 || out != "b is not running.\n" {
		t.Errorf("%d, %q", code, out)
	}
	expect(t, w.calls(), "helper list", "helper stop a", "helper list")
	if code, _, errs := w.run("stop", "c"); code != 1 || !strings.Contains(errs, "a, b") {
		t.Errorf("%d, %q", code, errs)
	}
}

func TestRemoveAsksFirst(t *testing.T) {
	for answer, removes := range map[string]bool{"y\n": true, "yes\n": true, "Y\n": true, "\n": false, "n\n": false, "yeah\n": false, "": false} {
		w := newWorld(t)
		write(t, w.home+"/vms", `[{"name":"a","disk_used":1200000000}]`)
		w.entered(t, "a", 72*time.Hour)
		code, out, _ := w.typing(answer, "rm", "a")
		if !strings.Contains(out, "a (1.2 GB, last entered 3 days ago)") {
			t.Errorf("it asks %q", out)
		}
		removed := strings.Contains(strings.Join(w.calls(), "\n"), "helper remove a")
		_, err := os.Stat(w.home + "/.local/share/brig/vms/a")
		if removed != removes || (err != nil) != removes || (code == 0) != removes {
			t.Errorf("after %q: removed %v, keys gone %v, code %d", answer, removed, err != nil, code)
		}
	}
}

func TestRemoveWithoutATerminalNeedsYes(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a"}]`)
	if code, _, errs := w.run("rm", "a"); code != 1 || !strings.Contains(errs, "--yes") {
		t.Errorf("%d, %q", code, errs)
	}
	if code, out, _ := w.run("rm", "a", "--yes"); code != 0 || out != "Removed a.\n" {
		t.Errorf("%d, %q", code, out)
	}
	expect(t, w.calls(), "helper list", "helper list", "helper remove a")
}

func TestAFailedRemoveKeepsTheKeys(t *testing.T) {
	w := newWorld(t)
	w.program(t, "sudo", `case "$*" in *" list") echo '[{"name":"a"}]' ;; *) echo "busy" >&2; exit 1 ;; esac`)
	w.entered(t, "a", time.Hour)
	if code, _, errs := w.run("rm", "a", "--yes"); code != 1 || !strings.Contains(errs, "busy") {
		t.Errorf("%d, %q", code, errs)
	}
	if _, err := os.Stat(w.home + "/.local/share/brig/vms/a"); err != nil {
		t.Error("the keys are gone, and the VM is not")
	}
}

// Nobody should have to press Ctrl+C twice at this question.
func TestCtrlCAnswersTheQuestion(t *testing.T) {
	w := newWorld(t)
	write(t, w.home+"/vms", `[{"name":"a"}]`)
	ctx, cancel := context.WithCancel(context.Background())
	silent, typist := io.Pipe()
	defer typist.Close()
	var out, errs bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"rm", "a"}, system{stdin: silent, stdout: &out, stderr: &errs, terminal: true, getenv: func(k string) string { return w.env[k] }})
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case code := <-done:
		if code != 1 || !strings.Contains(out.String(), "Nothing is deleted") {
			t.Errorf("%d, %q, %q", code, out.String(), errs.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("it still waits for an answer")
	}
	if c := strings.Join(w.calls(), " "); strings.Contains(c, "remove") {
		t.Errorf("it ran %s", c)
	}
}
