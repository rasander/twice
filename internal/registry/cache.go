package registry

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Private

// Date files contain only immutable platform metadata. A missing or
// unwritable cache must not block browsing.
func (c *Client) dateDir(repository string) string {
	return filepath.Join(c.CacheDir, fmt.Sprintf("%x", sha256.Sum256([]byte(repository))))
}

func (c *Client) hasDates(repository string) bool {
	if c.CacheDir == "" {
		return false
	}
	info, err := os.Stat(c.dateDir(repository))
	return err == nil && info.IsDir()
}

func (c *Client) datePath(repository, platform string, digest v1.Hash) string {
	key := sha256.Sum256([]byte(platform + "\x00" + digest.String()))
	return filepath.Join(c.dateDir(repository), fmt.Sprintf("%x", key))
}

// A valid config can omit its creation date. Cache that fact as a zero
// timestamp, while missing or damaged entries still need a lookup.
func (c *Client) loadDate(repository, platform string, digest v1.Hash) (time.Time, bool) {
	if c.CacheDir == "" {
		return time.Time{}, false
	}
	raw, err := os.ReadFile(c.datePath(repository, platform, digest))
	if err != nil {
		return time.Time{}, false
	}
	date, err := time.Parse(time.RFC3339Nano, string(raw))
	return date, err == nil
}

func (c *Client) saveDate(repository, platform string, digest v1.Hash, date time.Time) {
	if c.CacheDir == "" {
		return
	}
	path := c.datePath(repository, platform, digest)
	if os.MkdirAll(filepath.Dir(path), 0700) == nil {
		writeCacheFile(path, []byte(date.UTC().Format(time.RFC3339Nano)))
	}
}

// Helpers

// Readers always see either the previous record or the complete update.
func writeCacheFile(path string, data []byte) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cache-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if tmp.Close() == nil && err == nil {
		_ = os.Rename(tmp.Name(), path)
	}
}
