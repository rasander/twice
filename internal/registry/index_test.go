package registry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailedChecksPreserveTheLastSuccessfulObservation(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	c := f.client(t)
	f.finish(t, c, f.scan(t, c, false))
	path := c.indexPath(f.repo)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Zero(t, info.Mode().Perm()&0077)
	key := tagKey("v1.0.0")
	before := readIndex(path).Tags[key]
	for _, failure := range []error{context.Canceled, ErrRateLimit, errors.New("unavailable")} {
		scan := f.scan(t, c, true)
		scan.Record("v1.0.0", Metadata{}, failure)
		after := readIndex(path).Tags[key]
		assert.Equal(t, before.Checked, after.Checked)
		assert.Equal(t, before.Digest, after.Digest)
		assert.Equal(t, before.Unchanged, after.Unchanged)
	}
	retry := f.scan(t, f.client(t), false)
	assert.True(t, retry.Pending["v1.0.0"])
	assert.Equal(t, before.Digest, retry.Images["v1.0.0"].Digest)
}

func TestConcurrentIndexWritesKeepNewerObservationsAndDeletions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tags-v1.json")
	now := time.Now().UTC().Add(-time.Hour)
	old := tagRecord{Digest: "sha256:" + strings.Repeat("a", 64), Checked: now}
	fresh := tagRecord{Digest: "sha256:" + strings.Repeat("b", 64), Checked: now.Add(time.Minute)}
	first := tagIndex{Version: 1, Listed: now, Tags: map[string]tagRecord{
		tagKey("a"): fresh, tagKey("b"): old, tagKey("removed"): fresh,
	}}
	second := tagIndex{Version: 1, Listed: now.Add(time.Second), Tags: map[string]tagRecord{
		tagKey("a"): old, tagKey("b"): fresh,
	}}
	var wg sync.WaitGroup
	for _, idx := range []tagIndex{first, second} {
		wg.Go(func() { idx.snapshot().save(path) })
	}
	wg.Wait()
	got := readIndex(path)
	assert.Equal(t, second.Listed, got.Listed)
	assert.Equal(t, map[string]tagRecord{tagKey("a"): fresh, tagKey("b"): fresh}, got.Tags)
}

func TestBusyIndexDoesNotBlockLiveReleaseCheck(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	c := f.client(t)
	f.finish(t, c, f.scan(t, c, false))
	path := c.indexPath(f.repo)
	before := readIndex(path)
	lock, err := os.OpenFile(path+".lock", os.O_RDWR, 0600)
	require.NoError(t, err)
	defer lock.Close()
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	f.add("v1.0.0", 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		digest, err := c.Resolve(t.Context(), f.repo, "v1.0.0")
		assert.NoError(t, err)
		assert.NotEqual(t, before.Tags[tagKey("v1.0.0")].Digest, digest)
	}()
	select {
	case <-done:
		assert.Equal(t, before, readIndex(path))
	case <-time.After(2 * time.Second):
		t.Fatal("live release check is waiting for an optional cache write")
	}
}

func TestInvalidTagIndexFallsBackToLiveLookups(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	c := f.client(t)
	path := c.indexPath(f.repo)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	for _, bad := range []string{"broken", `{"version":99,"tags":{}}`} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
		scan := f.scan(t, f.client(t), false)
		assert.Empty(t, scan.Images)
		assert.True(t, scan.Pending["v1.0.0"])
	}
}
