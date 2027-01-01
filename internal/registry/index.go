package registry

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type tagRecord struct {
	Digest    string    `json:"digest"`
	Checked   time.Time `json:"checked"`
	Moved     time.Time `json:"moved,omitzero"`
	Unchanged int       `json:"unchanged"`
	Recheck   bool      `json:"recheck,omitempty"`
}

type tagIndex struct {
	Version int                  `json:"version"`
	Listed  time.Time            `json:"listed"`
	Tags    map[string]tagRecord `json:"tags"`
}

// Private

func (c *Client) indexPath(repository string) string {
	if c.CacheDir == "" {
		return ""
	}
	return filepath.Join(c.dateDir(repository), "tags-v1.json")
}

func (idx tagIndex) save(path string) {
	if path == "" || os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return
	}
	defer lock.Close()
	// A live digest check can invalidate the cache while the deployment
	// lock is held. Allow brief contention, then skip the optional write.
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	idx = idx.merge(readIndex(path))
	if data, err := json.Marshal(idx); err == nil {
		writeCacheFile(path, data)
	}
}

// Merge into the newest complete listing so a late scan cannot restore
// deleted tags. Both inputs are private snapshots.
func (idx tagIndex) merge(other tagIndex) tagIndex {
	if other.Listed.After(idx.Listed) {
		idx, other = other, idx
	}
	now := time.Now()
	for key, current := range idx.Tags {
		r, ok := other.Tags[key]
		if !ok {
			continue
		}
		switch {
		case r.Checked.After(current.Checked) && validRecord(r, now):
			idx.Tags[key] = r
		case r.Recheck && r.Digest == current.Digest && r.Checked.Equal(current.Checked):
			// Invalidating an alias leaves its last successful check intact.
			// Only a newer observation can clear the pending check.
			current.Recheck = true
			idx.Tags[key] = current
		}
	}
	return idx
}

func (idx tagIndex) snapshot() tagIndex {
	idx.Tags = maps.Clone(idx.Tags)
	return idx
}

// Helpers

func readIndex(path string) tagIndex {
	var idx tagIndex
	if path == "" {
		return idx
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &idx) != nil || idx.Version != 1 || idx.Listed.After(time.Now()) {
		return tagIndex{}
	}
	return idx
}

func tagKey(tag string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(tag)))
}

func validRecord(r tagRecord, now time.Time) bool {
	digest, err := v1.NewHash(r.Digest)
	return err == nil && digest.Algorithm == "sha256" && !r.Checked.IsZero() &&
		!r.Checked.After(now) && !r.Moved.After(r.Checked) && r.Unchanged >= 0 && r.Unchanged <= 3
}
