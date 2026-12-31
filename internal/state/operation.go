package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/rasander/twice/internal/deploylog"
)

type Attempt struct {
	Started    time.Time         `json:"started"`
	Finished   time.Time         `json:"finished,omitzero"`
	Deployment string            `json:"deployment,omitempty"`
	Project    string            `json:"project"`
	Action     string            `json:"action"`
	Services   []string          `json:"services"`
	Tag        string            `json:"tag,omitempty"`
	Digest     string            `json:"digest,omitempty"`
	Result     string            `json:"result,omitempty"`
	Events     []deploylog.Event `json:"events,omitempty"`
}

// Recent reads only the tail of the project journal, newest first. Attempts
// written by earlier versions still have their original summary.
func (s *Store) Recent(project, deployment string) ([]Attempt, error) {
	if !projectName.MatchString(project) {
		return nil, errors.New("invalid project")
	}
	f, err := os.Open(s.history(project))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Include the preceding byte so a complete line at the boundary survives.
	start := max(0, info.Size()-(2<<20)-1)
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return nil, err
	}
	if start > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	var result []Attempt
	for len(data) > 0 && len(result) < 20 {
		data = bytes.TrimSpace(data)
		idx := bytes.LastIndexByte(data, '\n') + 1
		var a Attempt
		err := json.Unmarshal(data[idx:], &a)
		data = data[:idx]
		if err == nil && a.Project == project && (a.Deployment == "" || a.Deployment == deployment) {
			result = append(result, a)
		}
	}
	return result, nil
}

// Lock takes nonblocking locks in a stable order, including both ends of a promotion.
func (s *Store) Lock(projects ...string) (func(), error) {
	keys := slices.Clone(projects)
	slices.Sort(keys)
	var open []*os.File
	unlock := func() {
		for _, f := range open {
			f.Close()
		}
	}
	dir := filepath.Join(filepath.Dir(s.dir), "locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	for _, key := range slices.Compact(keys) {
		if !projectName.MatchString(key) {
			unlock()
			return nil, errors.New("invalid project lock")
		}
		f, err := os.OpenFile(filepath.Join(dir, key+".lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			unlock()
			return nil, err
		}
		open = append(open, f)
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			unlock()
			return nil, fmt.Errorf("another operation holds the lock for %s", key)
		}
	}
	return unlock, nil
}

func (s *Store) Pending(project string) (bool, error) {
	if !projectName.MatchString(project) {
		return false, errors.New("invalid project")
	}
	_, err := os.Stat(s.pending(project))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Begin runs with the project lock held. Preserve a previous interrupted attempt.
func (s *Store) Begin(a Attempt) error {
	pending, err := s.Pending(a.Project)
	if err != nil {
		return err
	}
	path := s.pending(a.Project)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if pending {
		if err := os.Rename(path, fmt.Sprintf("%s.%d.interrupted", path, time.Now().UnixNano())); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return a.write(f)
}

func (s *Store) Finish(a Attempt) error {
	if !projectName.MatchString(a.Project) {
		return errors.New("invalid project")
	}
	f, err := os.OpenFile(s.history(a.Project), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	// Preserve an interrupted write without joining the next record to it.
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			if _, err := f.WriteString("\n"); err != nil {
				return err
			}
		}
	}
	if err := a.write(f); err != nil {
		return err
	}
	return os.Remove(s.pending(a.Project))
}

// Private

func (a Attempt) write(f *os.File) error {
	if err := json.NewEncoder(f).Encode(a); err != nil {
		return err
	}
	return f.Sync()
}

func (s *Store) pending(project string) string {
	return filepath.Join(filepath.Dir(s.dir), "operations", project+".pending.json")
}

func (s *Store) history(project string) string {
	return filepath.Join(filepath.Dir(s.dir), "operations", project+".jsonl")
}
