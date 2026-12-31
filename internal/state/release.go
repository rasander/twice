// Package state stores the last verified release for each local Compose project.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const DefaultDir = "/var/lib/twice"

var (
	ErrTargetChanged = errors.New("saved release belongs to a different deployment, repository or service list")
	projectName      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	digest           = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	tag              = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
)

// Target comes from the current catalog and rendered Compose configuration.
type Target struct {
	Deployment string   `json:"deployment"`
	Project    string   `json:"project"`
	Repository string   `json:"repository"`
	Services   []string `json:"services"`
}

type Release struct {
	Target
	Tag        string    `json:"tag"`
	Digest     string    `json:"digest"`
	VerifiedAt time.Time `json:"verified_at"`
}

type record struct {
	Version int `json:"version"`
	Release
}

type Store struct {
	dir string
}

func New(stateDir string) (*Store, error) {
	if stateDir == "" {
		stateDir = DefaultDir
	}
	if !filepath.IsAbs(stateDir) {
		return nil, errors.New("state_dir must be an absolute path")
	}
	return &Store{dir: filepath.Join(stateDir, "releases")}, nil
}

// Load never creates state. A project with no saved release returns fs.ErrNotExist.
func (s *Store) Load(target Target) (Release, error) {
	if !projectName.MatchString(target.Project) {
		return Release{}, errors.New("invalid Compose project name")
	}
	data, err := os.ReadFile(filepath.Join(s.dir, target.Project+".json"))
	if err != nil {
		return Release{}, err
	}
	var saved record
	if err := json.Unmarshal(data, &saved); err != nil {
		return Release{}, fmt.Errorf("decode release for %s: %w", target.Project, err)
	}
	if saved.Version != 1 {
		return Release{}, fmt.Errorf("unsupported release record version %d", saved.Version)
	}
	if saved.Project != target.Project || saved.Deployment != target.Deployment ||
		saved.Repository != target.Repository || !slices.Equal(saved.Services, target.Services) {
		return Release{}, ErrTargetChanged
	}
	if err := saved.validate(); err != nil {
		return Release{}, err
	}
	return saved.Release, nil
}

// CheckWritable checks the destination before a confirmed deployment starts.
func (s *Store) CheckWritable() error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".probe-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	return f.Close()
}

// SaveVerified is called after the caller has verified the running containers.
// Write beside the destination so readers see either complete record on rename.
func (s *Store) SaveVerified(r Release) error {
	if err := r.validate(); err != nil {
		return err
	}
	if _, err := s.Load(r.Target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(record{Version: 1, Release: r}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".release-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(data, '\n')); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, r.Project+".json"))
}

// Private

func (r Release) validate() error {
	if r.Deployment == "" || r.Repository == "" || strings.ContainsAny(r.Repository, "@ \t\r\n") ||
		strings.Contains(filepath.Base(r.Repository), ":") || len(r.Services) == 0 || slices.Contains(r.Services, "") {
		return errors.New("invalid release target")
	}
	if !tag.MatchString(r.Tag) || !digest.MatchString(r.Digest) || r.VerifiedAt.IsZero() {
		return errors.New("a verified release needs a tag, SHA-256 digest and verification time")
	}
	return nil
}
