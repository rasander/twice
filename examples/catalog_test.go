package examples

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/config"
)

func TestShopCatalog(t *testing.T) {
	root, err := os.Getwd()
	require.NoError(t, err)
	t.Chdir(t.TempDir())
	deployments := catalog(t, filepath.Join(root, "twice.yaml"))
	for env, timeout := range map[string]time.Duration{"production": 90 * time.Second, "staging": 45 * time.Second} {
		id := "shop/" + env
		d := deployments[id]
		assert.Equal(t, "shop-"+env, d.Project)
		assert.Equal(t, []string{filepath.Join(root, "shop", "compose.yaml"), filepath.Join(root, id, "compose.yaml")}, d.Compose)
		assert.Equal(t, timeout, d.WaitTimeout)
		assert.Equal(t, []string{"web", "worker"}, d.ReleaseServices)
		assert.Equal(t, []string{"sh"}, d.Console)
		assert.Equal(t, filepath.Join(root, ".twice-state"), d.StateDir)
		for _, path := range d.Compose {
			assert.FileExists(t, path)
		}
	}
}

// Helpers

func catalog(t *testing.T, path string) map[string]config.Deployment {
	t.Helper()
	c, err := config.Load(path)
	require.NoError(t, err)
	deployments := map[string]config.Deployment{}
	for _, d := range c.Deployments {
		require.Empty(t, d.Issue)
		deployments[d.ID] = d
	}
	return deployments
}
