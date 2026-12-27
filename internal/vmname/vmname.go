// Package vmname says what a VM may be called, and finds a name for a new one
// in the address of its repository.
//
// A name becomes a folder, a systemd unit and a host name, so it is kept to
// characters that mean nothing special to any of them.
package vmname

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// Max is the length of the longest name.
const Max = 32

// Check returns an error unless name can be the name of a VM.
func Check(name string) error {
	if len(name) == 0 || len(name) > Max || name[0] == '-' || strings.ContainsFunc(name, func(r rune) bool { return !allowed(r) }) {
		return fmt.Errorf("%q cannot be a name: use up to %d of a-z, 0-9 and -, and do not start with -", name, Max)
	}
	return nil
}

func allowed(r rune) bool {
	return 'a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-'
}

// CheckURL returns an error unless raw is the address of a repository that can
// be cloned without credentials.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") == "" {
		return fmt.Errorf("cannot clone %q: brig clones public repositories over HTTPS, such as https://github.com/someone/repo", raw)
	}
	return nil
}

// FromURL makes a name out of the last part of a repository's address.
func FromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	last := strings.TrimSuffix(path.Base(u.Path), ".git")
	var b strings.Builder
	for _, r := range strings.ToLower(last) {
		if !allowed(r) {
			r = '-'
		}
		// A run of separators becomes one, and none starts the name.
		if r != '-' || b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteRune(r)
		}
	}
	name := b.String()
	name = strings.TrimRight(name[:min(len(name), Max)], "-")
	if name == "" {
		return "", errors.New("cannot find a name in " + raw + ": give one with --name")
	}
	return name, nil
}
