// Package config reads brig's config file. Every setting has a default, and so
// does the file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

// Config is the config file. What a VM gets from it is fixed when the VM is
// made.
type Config struct {
	CPUs        int    `yaml:"cpus"`
	Memory      Size   `yaml:"memory"`
	Disk        Size   `yaml:"disk"`
	IdleMinutes int    `yaml:"idle_minutes"` // 0 is never
	DNS         string `yaml:"dns"`
	Image       Image  `yaml:"image"`
}

// Image is what goes into the base image that all VMs share.
type Image struct {
	Dockerfile string   `yaml:"dockerfile"` // instead of brig's own
	Copy       []string `yaml:"copy"`       // from the home folder
}

// Path is $XDG_CONFIG_HOME/brig/config.yaml, else ~/.config/brig/config.yaml.
func Path(getenv func(string) string) string {
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "brig", "config.yaml")
}

// Load reads the config file. What it does not say keeps its default.
func Load(path string) (Config, error) {
	c := Config{CPUs: 4, Memory: 2048, Disk: 20480, IdleMinutes: 15, DNS: "9.9.9.9"}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return Config{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && err != io.EOF { // EOF: nothing in it
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Size is an amount of memory or disk in MiB, written as 512M or 2G.
type Size int

var size = regexp.MustCompile(`^([1-9][0-9]{0,8})([MmGg])$`)

// ParseSize reads a size.
func ParseSize(text string) (Size, error) {
	m := size.FindStringSubmatch(text)
	if m == nil {
		return 0, fmt.Errorf("%q is not a size: write it as 512M or 2G", text)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, err
	}
	if strings.EqualFold(m[2], "g") {
		n *= 1024
	}
	return Size(n), nil
}

// UnmarshalYAML reads a size from the config file.
func (s *Size) UnmarshalYAML(node *yaml.Node) error {
	got, err := ParseSize(node.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	*s = got
	return nil
}
