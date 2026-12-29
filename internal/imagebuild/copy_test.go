package imagebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// home makes a home folder with some settings and some secrets in it.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{
		".config/nvim/init.lua", ".config/lazygit/config.yml", ".config/gh/hosts.yml", ".ssh/id_ed25519", ".claude/x", ".claude.json",
		".gnupg/x", ".aws/credentials", ".kube/config", ".netrc", ".git-credentials", ".npmrc", ".docker/config.json", ".vimrc", ".sshrc",
	} {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsMayBeCopied(t *testing.T) {
	dir := home(t)
	link(t, filepath.Join(dir, ".config/nvim"), filepath.Join(dir, "vim-link"))
	for _, p := range []string{"~/.config/nvim", "~/.config/nvim/", "~/.config/lazygit/config.yml", "~/.vimrc", "~/.sshrc", "~/vim-link", filepath.Join(dir, ".vimrc")} {
		if err := CheckCopy(dir, p); err != nil {
			t.Errorf("CheckCopy(%q) = %v", p, err)
		}
	}
}

func TestCredentialsMayNot(t *testing.T) {
	dir := home(t)
	link(t, filepath.Join(dir, ".ssh"), filepath.Join(dir, ".config", "innocent"))
	link(t, "../.ssh/id_ed25519", filepath.Join(dir, ".config", "key"))
	for _, p := range []string{
		"~/.claude", "~/.claude.json", "~/.claude/x", "~/.ssh", "~/.ssh/id_ed25519", "~/.gnupg", "~/.aws", "~/.kube", "~/.config/gh",
		"~/.config/gh/hosts.yml", "~/.netrc", "~/.git-credentials", "~/.npmrc", "~/.docker",
		"~", "~/", "~/.config", "~/.config/nvim/../..", "~/.config/innocent", "~/.config/key",
	} {
		if err := CheckCopy(dir, p); err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Errorf("CheckCopy(%q) = %v; want an error about credentials", p, err)
		}
	}
}

func TestOnlyWhatIsInTheHomeFolder(t *testing.T) {
	dir := home(t)
	link(t, "/etc", filepath.Join(dir, "etc"))
	for _, p := range []string{"/etc/passwd", "/", "~/../x", "~/etc", "~other/.vimrc", ".vimrc", "", "~/.missing"} {
		if err := CheckCopy(dir, p); err == nil {
			t.Errorf("CheckCopy(%q) passes", p)
		}
	}
}

func TestStagingKeepsPlacesAndDoesNotFollowLinks(t *testing.T) {
	dir, out := home(t), t.TempDir()
	link(t, "../../.ssh/id_ed25519", filepath.Join(dir, ".config/nvim/key"))
	if err := stage(dir, []string{"~/.config/nvim", "~/.vimrc"}, out); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(out, ".config/nvim/init.lua")); err != nil || string(data) != ".config/nvim/init.lua" {
		t.Errorf("init.lua: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(out, ".vimrc")); err != nil {
		t.Error(err)
	}
	if target, err := os.Readlink(filepath.Join(out, ".config/nvim/key")); err != nil || target != "../../.ssh/id_ed25519" {
		t.Errorf("a link inside a copied folder became something else: %q, %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(out, ".ssh")); err == nil {
		t.Error("the key itself was copied")
	}
	if err := stage(dir, []string{"~/.ssh"}, out); err == nil {
		t.Error("staging does not check its paths")
	}
}
