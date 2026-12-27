package vmname

import (
	"strings"
	"testing"
)

func TestNamesThatAreAllowed(t *testing.T) {
	for _, name := range []string{"a", "a-b", "0x", "sketchy-repo", strings.Repeat("a", 32)} {
		if err := Check(name); err != nil {
			t.Errorf("Check(%q) = %v", name, err)
		}
	}
}

func TestNamesThatAreRefused(t *testing.T) {
	for _, name := range []string{"", "-a", "A", "a_b", "a.b", "a/b", "..", strings.Repeat("a", 33), "é", "a\n", "a b", "a%i"} {
		if Check(name) == nil {
			t.Errorf("Check(%q) passes", name)
		}
	}
}

func TestTheNameComesFromTheLastPartOfTheURL(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/someone/sketchy-repo":                       "sketchy-repo",
		"https://github.com/a/Sketchy_Repo.js.git":                      "sketchy-repo-js",
		"https://github.com/a/b/":                                       "b",
		"https://example.com/a/-x-":                                     "x",
		"https://example.com/a/a__b":                                    "a-b",
		"https://example.com/" + strings.Repeat("a", 40):                strings.Repeat("a", 32),
		"https://example.com/" + strings.Repeat("a", 31) + "-bbbbbbbbb": strings.Repeat("a", 31),
	} {
		got, err := FromURL(url)
		if err != nil || got != want {
			t.Errorf("FromURL(%q) = %q, %v; want %q", url, got, err, want)
		}
		if err := Check(got); err != nil {
			t.Errorf("FromURL(%q) gives a name that is refused: %v", url, err)
		}
	}
}

func TestAURLWithoutAUsableNameAsksForOne(t *testing.T) {
	for _, url := range []string{"https://github.com/", "https://github.com", "https://example.com/a/___", "https://example.com/a/.git"} {
		if got, err := FromURL(url); err == nil || !strings.Contains(err.Error(), "--name") {
			t.Errorf("FromURL(%q) = %q, %v; want an error that names --name", url, got, err)
		}
	}
}

func TestOnlyPublicHTTPSRepositories(t *testing.T) {
	for _, url := range []string{"https://github.com/a/b", "https://example.com:8443/a/b.git"} {
		if err := CheckURL(url); err != nil {
			t.Errorf("CheckURL(%q) = %v", url, err)
		}
	}
	for _, url := range []string{
		"http://github.com/a/b", "git@github.com:a/b", "ssh://git@github.com/a/b", "file:///etc", "ext::sh -c id",
		"--upload-pack=x", "https://user:pw@example.com/r", "https://user@example.com/r", "https://", "https:///a", "https://github.com",
		"https://github.com/", "", "github.com/a/b", "https://github.com/a/b\n",
	} {
		if err := CheckURL(url); err == nil {
			t.Errorf("CheckURL(%q) passes", url)
		} else if !strings.Contains(err.Error(), "public repositories over HTTPS") {
			t.Errorf("CheckURL(%q) does not say what works: %v", url, err)
		}
	}
}
