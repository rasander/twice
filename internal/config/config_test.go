package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDeploymentFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "folder with spaces")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "one"), 0700))
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		return path
	}
	root := write("twice.yaml", "version: 1\ndeployments:\n  shop/staging: one/settings.yaml\n  shop/production: prod.yaml\n")
	base := write("base.yaml", "services: {}")
	overrides := write("one/local.yaml", "services: {}")
	settings := "project: test\ncompose: [../base.yaml, local.yaml]\nrelease_services: [web]\n"
	write("one/settings.yaml", settings)
	write("prod.yaml", "unknown: secret-sentinel")
	load := func() Catalog { c, err := Load(root); require.NoError(t, err); return c }
	t.Chdir(t.TempDir())
	c := load()
	require.Len(t, c.Deployments, 2)
	prod := c.Deployments[0]
	assert.Equal(t, "shop/production", prod.ID)
	assert.Contains(t, prod.Issue, "unknown field")
	assert.NotContains(t, prod.Issue, "secret-sentinel")
	stage := c.Deployments[1]
	assert.Empty(t, stage.Issue)
	assert.Equal(t, []string{base, overrides}, stage.Compose)
	assert.Equal(t, 90*time.Second, stage.WaitTimeout)
	assert.Equal(t, []string{"sh"}, stage.Console)
	write("one/local.yaml", "# changed")
	assert.NotEqual(t, stage.Revision, load().Deployments[1].Revision)
	write("prod.yaml", "project: test\ncompose: [base.yaml]\nrelease_services: [web]\n")
	for _, d := range load().Deployments {
		assert.Contains(t, d.Issue, "duplicate project")
	}
	write("one/settings.yaml", "project: stage\ncompose: [local.yaml]\nrelease_services: [web, web]")
	assert.Contains(t, load().Deployments[1].Issue, "duplicate release_services")
	write("one/settings.yaml", "project: stage\ncompose: [missing.yaml]\nrelease_services: [web]")
	assert.Contains(t, load().Deployments[1].Issue, "missing.yaml")
}

func TestInvalidCatalog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "twice.yaml")
	for _, body := range []string{
		"version: 2\ndeployments: {}",
		"version: 1\ndeployments: {}\n---\nversion: 1",
		"version: 1\ndeployments: {bad: foo}",
		"version: 1\ndeployments: {}\nstate_dir: ../",
		"version: 1\ndeployments: {}\nstate_dir: ./../outside",
		"version: 1\ndeployments:\n  app/prod: a\n  app/prod: b",
		"version: 1\ndeployments: {}\ndefaults: {wait_timeout: secret-sentinel}",
	} {
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		_, err := Load(path)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret-sentinel")
	}
}
