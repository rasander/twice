package state

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStateDirectory(t *testing.T) {
	assert.Equal(t, "/var/lib/twice/releases", openStore(t, "").dir)
	_, err := New("relative/path")
	assert.Error(t, err)
}

func TestReleasePersistence(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	prod := testRelease()
	_, err := s.Load(prod.Target)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	assert.NoDirExists(t, filepath.Join(dir, "releases"))

	stage := prod
	stage.Deployment, stage.Project = "shop/staging", "shop-staging"
	stage.Tag, stage.Digest = "v1.11.0", "sha256:"+strings.Repeat("b", 64)
	for _, r := range []Release{prod, stage} {
		require.NoError(t, s.SaveVerified(r))
		info, err := os.Stat(filepath.Join(dir, "releases", r.Project+".json"))
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0077)
	}
	reopened := openStore(t, dir)
	for _, want := range []Release{prod, stage} {
		got, err := reopened.Load(want.Target)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestInvalidUpdatesKeepPreviousRelease(t *testing.T) {
	s := openStore(t, t.TempDir())
	original := testRelease()
	require.NoError(t, s.SaveVerified(original))
	other := original.Target
	other.Services = []string{"worker"}
	_, err := s.Load(other)
	assert.ErrorIs(t, err, ErrTargetChanged)

	for _, change := range []func(*Release){
		func(r *Release) { r.Project = "../another" },
		func(r *Release) { r.Digest = "latest" },
		func(r *Release) { r.VerifiedAt = time.Time{} },
		func(r *Release) { r.Deployment = "other/staging" },
		func(r *Release) { r.Repository = "registry.example.com/acme/other" },
		func(r *Release) { r.Services = []string{"redis"} },
	} {
		changed := original
		change(&changed)
		assert.Error(t, s.SaveVerified(changed))
	}
	got, err := s.Load(original.Target)
	require.NoError(t, err)
	assert.Equal(t, original, got)
}

func TestUnreadableRecordIsPreserved(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	r := testRelease()
	require.NoError(t, s.SaveVerified(r))
	path := filepath.Join(dir, "releases", r.Project+".json")
	for _, data := range []string{`{"version":`, `{"version":2}`} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		require.Error(t, s.SaveVerified(r))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, data, string(got))
	}
}

func TestInterruptedAttemptAndLocking(t *testing.T) {
	s := openStore(t, t.TempDir())
	unlock, err := s.Lock("b", "a")
	require.NoError(t, err)
	_, err = s.Lock("a", "b")
	assert.ErrorContains(t, err, "lock")
	a := Attempt{Project: "a", Action: "Deploy", Started: time.Now()}
	require.NoError(t, s.Begin(a))
	unlock()
	pending, err := s.Pending("a")
	require.NoError(t, err)
	assert.True(t, pending)
	unlock, err = s.Lock("a")
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, s.Begin(a))
	a.Result = "verified"
	require.NoError(t, s.Finish(a))
	pending, err = s.Pending("a")
	require.NoError(t, err)
	assert.False(t, pending)
	files, err := filepath.Glob(s.pending("a") + ".*.interrupted")
	require.NoError(t, err)
	assert.Len(t, files, 1)
}

// Helpers

func testRelease() Release {
	return Release{
		Deployment: "shop/production",
		Project:    "shop-production",
		Repository: "registry.example.com/acme/shop",
		Services:   []string{"web"},
		Tag:        "v1.10.0",
		Digest:     "sha256:" + strings.Repeat("a", 64),
		VerifiedAt: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC),
	}
}

func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := New(dir)
	require.NoError(t, err)
	return store
}
