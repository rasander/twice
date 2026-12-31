//go:build compose

package examples

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/state"
)

const shopRepository = "index.docker.io/library/busybox"

func TestSavedReleasesAndPromotion(t *testing.T) {
	samples, err := filepath.Abs("testdata")
	require.NoError(t, err)
	fixtures, err := state.New(samples)
	require.NoError(t, err)
	deployments := catalog(t, "twice.yaml")
	load := func(id string) state.Release {
		t.Helper()
		d := deployments[id]
		r, err := fixtures.Load(state.Target{
			Deployment: id, Project: d.Project, Repository: shopRepository, Services: d.ReleaseServices,
		})
		require.NoError(t, err)
		return r
	}
	prod, stage := load("shop/production"), load("shop/staging")
	require.NotEqual(t, prod.Digest, stage.Digest)

	dir := t.TempDir()
	store, err := state.New(dir)
	require.NoError(t, err)
	promoted := prod
	promoted.Tag, promoted.Digest = stage.Tag, stage.Digest
	promoted.VerifiedAt = stage.VerifiedAt.Add(time.Hour)
	for _, r := range []state.Release{prod, stage, promoted} {
		checkRelease(t, deployments[r.Deployment], r.Repository+"@"+r.Digest)
		require.NoError(t, store.SaveVerified(r))
		t.Logf("%s  %s  %.19s…", r.Deployment, r.Tag, r.Digest)
	}
	reopened, err := state.New(dir)
	require.NoError(t, err)
	for _, want := range []state.Release{promoted, stage} {
		got, err := reopened.Load(want.Target)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

func TestWebOnlyRelease(t *testing.T) {
	d := catalog(t, "twice.yaml")["shop/production"]
	d.ReleaseServices = []string{"web"}
	checkRelease(t, d, shopRepository+"@sha256:"+strings.Repeat("a", 64))
}

// Helpers

func checkRelease(t *testing.T, d config.Deployment, image string) {
	t.Helper()
	client := compose.Client{Host: "unix:///unused"}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	base, err := client.Config(ctx, d, nil)
	require.NoError(t, err)
	overlay, err := client.Candidate(ctx, d, base, image)
	require.NoError(t, err)
	require.NotEmpty(t, overlay)
	reloaded, err := client.Config(ctx, d, nil)
	require.NoError(t, err)
	assert.Equal(t, base, reloaded)
	assert.Len(t, base.Services["web"].Volumes, 2)
	for _, name := range []string{"uploads", "reports", "redis-data"} {
		assert.Equal(t, d.Project+"_"+name, base.Volumes[name].Name)
	}
	assert.Equal(t, shopRepository, base.Repository)
	assert.Equal(t, "untagged", base.Declared)
	for _, service := range []string{"web", "worker"} {
		assert.Equal(t, "busybox", base.Services[service].Image)
	}
	assert.Equal(t, "redis:7-alpine", base.Services["redis"].Image)
}
