package imagebuild

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// secrets are places in the home folder that hold credentials. The base image
// is shared by every VM, and so readable by every repository.
var secrets = []string{
	".aws", ".azure", ".cargo/credentials.toml", ".claude", ".claude.json", ".config/chromium", ".config/gcloud", ".config/gh",
	".config/git/credentials", ".config/google-chrome", ".docker", ".git-credentials", ".gnupg", ".kube",
	".local/share/brig", ".local/share/keyrings", ".mozilla", ".netrc", ".npmrc", ".password-store", ".pypirc", ".ssh",
}

// CheckCopy returns an error unless path may go into the base image: it is in
// the home folder, and neither holds credentials nor is among them.
func CheckCopy(home, path string) error {
	_, _, err := resolve(home, path)
	return err
}

// resolve gives the place of path relative to the home folder, and the file or
// folder that is really there.
func resolve(home, path string) (place, real string, err error) {
	rest, inHome := strings.CutPrefix(path, "~/")
	switch {
	case path == "~":
		path = home
	case inHome:
		path = filepath.Join(home, rest)
	case !filepath.IsAbs(path):
		return "", "", fmt.Errorf("cannot copy %q: write it as ~/… or as a full path", path)
	}
	path = filepath.Clean(path)
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return "", "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", "", fmt.Errorf("cannot copy %s: %w", path, err)
	}
	named := filepath.Join(parent, filepath.Base(path))
	if real, err = filepath.EvalSymlinks(path); err != nil {
		return "", "", fmt.Errorf("cannot copy %s: %w", path, err)
	}
	// Both the name and what it leads to have to be fine.
	for _, p := range []string{named, real} {
		if !within(home, p) {
			return "", "", fmt.Errorf("cannot copy %s: it is not in your home folder", path)
		}
		for _, s := range secrets {
			if s = filepath.Join(home, s); within(s, p) || within(p, s) {
				return "", "", fmt.Errorf("will not copy %s: %s can hold credentials, and every VM could read them", path, s)
			}
		}
	}
	place, err = filepath.Rel(home, named)
	return place, real, err
}

// within reports whether path is dir or below it. Both are clean.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// stage copies paths to the same places below dir. Links inside a copied
// folder stay links, so that they do not bring in what they point to.
func stage(home string, paths []string, dir string) error {
	for _, path := range paths {
		place, real, err := resolve(home, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dir, place)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		info, err := os.Stat(real)
		if err != nil {
			return err
		}
		if info.IsDir() {
			err = os.CopyFS(to, os.DirFS(real))
		} else {
			var data []byte
			if data, err = os.ReadFile(real); err == nil {
				err = os.WriteFile(to, data, info.Mode().Perm())
			}
		}
		if err != nil {
			return fmt.Errorf("cannot copy %s: %w", path, err)
		}
	}
	return nil
}
