package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func load(t *testing.T, text string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestWithoutAFileEverythingIsTheDefault(t *testing.T) {
	want := Config{CPUs: 4, Memory: 2048, Disk: 20480, IdleMinutes: 15, DNS: "9.9.9.9"}
	for what, get := range map[string]func() (Config, error){
		"no file":       func() (Config, error) { return Load(filepath.Join(t.TempDir(), "none.yaml")) },
		"an empty file": func() (Config, error) { return load(t, "") },
		"only comments": func() (Config, error) { return load(t, "# nothing\n") },
	} {
		if got, err := get(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", what, got, err, want)
		}
	}
}

func TestWhatTheFileSaysWins(t *testing.T) {
	got, err := load(t, "cpus: 2\nmemory: 512M\ndisk: 40g\nidle_minutes: 0\ndns: 1.1.1.1\nimage:\n  dockerfile: ~/x/Dockerfile\n  copy: [~/.config/nvim]\n")
	want := Config{CPUs: 2, Memory: 512, Disk: 40960, IdleMinutes: 0, DNS: "1.1.1.1"}
	want.Image.Dockerfile, want.Image.Copy = "~/x/Dockerfile", []string{"~/.config/nvim"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v; want %+v", got, err, want)
	}
	if got, err := load(t, "cpus: 8\n"); err != nil || got.CPUs != 8 || got.Memory != 2048 {
		t.Errorf("one setting changes the others: %+v, %v", got, err)
	}
}

func TestSizesNeedAUnit(t *testing.T) {
	for text, want := range map[string]Size{"2G": 2048, "2g": 2048, "512M": 512, "512m": 512, "1G": 1024} {
		if got, err := ParseSize(text); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"", "2", "G", "-1G", "0G", "+1G", "2T", "1.5G", "2 G", "2GB", "99999999999999999999G", "9007199254740993G"} {
		if got, err := ParseSize(text); err == nil || !strings.Contains(err.Error(), "2G") {
			t.Errorf("ParseSize(%q) = %d, %v; want an error with an example", text, got, err)
		}
	}
}

func TestAMistakeIsNamedWithItsPlace(t *testing.T) {
	for text, want := range map[string]string{
		"cpus: 2\nmemroy: 2G\n": "memroy",
		"cpus: 2\nmemory: 2\n":  "2G",
		"cpus: 2\ncpus: [1]\n":  "line 2",
	} {
		_, err := load(t, text)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "config.yaml") || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("%q: %v; want the file, line 2 and %q", text, err, want)
		}
	}
}
