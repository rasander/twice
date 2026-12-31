// Package config loads the operator's catalog and deployment files without modifying them.
package config

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/rasander/twice/internal/state"
)

type Catalog struct {
	Path        string
	StateDir    string
	Deployments []Deployment
}

type Deployment struct {
	ID              string        `yaml:"-"`
	Path            string        `yaml:"-"`
	StateDir        string        `yaml:"-"`
	Issue           string        `yaml:"-"`
	Revision        string        `yaml:"-"`
	Project         string        `yaml:"project"`
	Compose         []string      `yaml:"compose"`
	ReleaseServices []string      `yaml:"release_services"`
	Console         []string      `yaml:"console"`
	WaitTimeout     time.Duration `yaml:"wait_timeout"`
}

var (
	idPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	projectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	servicePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)
	linePattern    = regexp.MustCompile(`line [0-9]+`)
	fieldPattern   = regexp.MustCompile(`field ([a-zA-Z0-9_-]+) not found`)
)

func (c Catalog) Find(id string) (Deployment, bool) {
	for _, d := range c.Deployments {
		if id == d.ID {
			return d, true
		}
	}
	return Deployment{}, false
}

func Load(path string) (Catalog, error) {
	root, err := filepath.Abs(path)
	if err != nil {
		return Catalog{}, err
	}
	var raw struct {
		Version  int
		StateDir string `yaml:"state_dir"`
		Defaults struct {
			WaitTimeout time.Duration `yaml:"wait_timeout"`
		}
		Deployments map[string]string
	}
	raw.Defaults.WaitTimeout = 90 * time.Second
	raw.StateDir = state.DefaultDir
	data, err := read(root, &raw)
	if err != nil {
		return Catalog{}, err
	}
	if raw.Version != 1 || raw.Deployments == nil {
		return Catalog{}, fmt.Errorf("%s: expected version 1 and deployments map", root)
	}
	if strings.HasPrefix(raw.StateDir, "./") && filepath.IsLocal(raw.StateDir) {
		raw.StateDir = resolve(root, raw.StateDir)
	}
	if !filepath.IsAbs(raw.StateDir) {
		return Catalog{}, fmt.Errorf("%s: state_dir must be absolute or start with ./ and stay within the catalog directory", root)
	}
	if raw.Defaults.WaitTimeout <= 0 {
		return Catalog{}, fmt.Errorf("%s: defaults.wait_timeout must be positive", root)
	}
	c := Catalog{Path: root, StateDir: filepath.Clean(raw.StateDir)}
	projects := map[string]int{}
	for id, ref := range raw.Deployments {
		if !idPattern.MatchString(id) {
			return Catalog{}, fmt.Errorf("%s: invalid deployment ID, expected app/environment", root)
		}
		d := Deployment{ID: id, Path: resolve(root, ref), StateDir: c.StateDir, WaitTimeout: raw.Defaults.WaitTimeout}
		if err := d.load(data); err != nil {
			d.Issue = err.Error()
		}
		if projectPattern.MatchString(d.Project) {
			if prev, ok := projects[d.Project]; ok {
				d.Issue = "duplicate project " + d.Project
				c.Deployments[prev].Issue = d.Issue
			}
			projects[d.Project] = len(c.Deployments)
		}
		c.Deployments = append(c.Deployments, d)
	}
	slices.SortFunc(c.Deployments, func(a, b Deployment) int { return strings.Compare(a.ID, b.ID) })
	return c, nil
}

// Private

func (d *Deployment) load(root []byte) error {
	data, err := read(d.Path, d)
	if err != nil {
		return err
	}
	problem := func(s string) error { return fmt.Errorf("%s: %s", d.Path, s) }
	if !projectPattern.MatchString(d.Project) {
		return problem("invalid project name")
	}
	if d.WaitTimeout <= 0 {
		return problem("wait_timeout must be positive")
	}
	if len(d.Compose) == 0 || len(d.ReleaseServices) == 0 {
		return problem("compose and release_services must be nonempty lists")
	}
	seen := map[string]bool{}
	for _, name := range d.ReleaseServices {
		if !servicePattern.MatchString(name) || seen[name] {
			return problem("invalid or duplicate release_services entry")
		}
		seen[name] = true
	}
	if len(d.Console) == 0 {
		d.Console = []string{"sh"}
	}
	if strings.TrimSpace(d.Console[0]) == "" {
		return problem("console needs an executable")
	}
	hash := sha256.New()
	for _, b := range [][]byte{root, data} {
		fmt.Fprintf(hash, "%x", sha256.Sum256(b))
	}
	for i, ref := range d.Compose {
		path := resolve(d.Path, ref)
		if ref == "" || path == d.Path {
			return problem("invalid compose path")
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("compose: %w", err)
		}
		d.Compose[i] = path
		fmt.Fprintf(hash, "%x", sha256.Sum256(contents))
	}
	d.Revision = fmt.Sprintf("%x", hash.Sum(nil))
	return nil
}

// Helpers

func resolve(file, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(filepath.Dir(file), path)
}

func read(path string, out any) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err = dec.Decode(out); err != nil {
		// Type errors may contain literal values. Keep only the location and field name.
		msg := "invalid YAML or field type"
		if field := fieldPattern.FindStringSubmatch(err.Error()); len(field) > 0 {
			msg = "unknown field " + field[1]
		}
		if strings.Contains(err.Error(), "already defined") {
			msg = "duplicate YAML key"
		}
		if line := linePattern.FindString(err.Error()); line != "" {
			msg += " at " + line
		}
		return nil, fmt.Errorf("%s: %s", path, msg)
	}
	if err = dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: expected one YAML document", path)
	}
	return b, nil
}
