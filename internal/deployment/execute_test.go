package deployment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/state"
)

func TestVerifyRejectsConflictingImageReferences(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	p := Plan{
		Target: Status{Health: "absent", Model: compose.Model{
			Repository: "example.com/shop",
			Services:   map[string]compose.Service{"web": {}},
		}},
		Services: []string{"web"},
		Digest:   digest,
	}
	web := compose.Instance{Service: "web", Status: "running", ImageID: "same-local-image", Ref: p.Image()}
	require.NoError(t, verify(p, []compose.Instance{web}, web.ImageID))
	for _, ref := range []string{"example.com/shop@sha256:" + strings.Repeat("b", 64), "example.com/other@" + digest} {
		web.Ref = ref
		assert.ErrorContains(t, verify(p, []compose.Instance{web}, web.ImageID), "another image")
	}
}

func TestPullDeniedBeforeApply(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0600))
		return path
	}
	root := write("twice.yaml", fmt.Sprintf("version: 1\nstate_dir: %q\ndeployments: {shop/staging: staging.yaml}", dir))
	write("staging.yaml", "project: test\nrelease_services: [web]\ncompose: [compose.yaml]")
	write("compose.yaml", "services: {web: {image: example.com/shop:latest}}")
	c, err := config.Load(root)
	require.NoError(t, err)
	d, ok := c.Find("shop/staging")
	require.True(t, ok)
	store, err := state.New(dir)
	require.NoError(t, err)
	r := state.Release{
		Deployment: d.ID, Project: d.Project, Repository: "example.com/shop", Services: d.ReleaseServices,
		Digest: "sha256:" + strings.Repeat("a", 64), Tag: "v1", VerifiedAt: time.Now().UTC(),
	}
	require.NoError(t, store.SaveVerified(r))

	pulled := false
	run := func(_ context.Context, call compose.Invocation) ([]byte, error) {
		has := func(arg string) bool { return slices.Contains(call.Args, arg) }
		switch {
		case has("--hash"):
			return []byte("web hash"), nil
		case has("config"):
			image := "example.com/shop:latest"
			if call.Input != nil {
				image = "example.com/shop@" + r.Digest
			}
			return fmt.Appendf(nil, `{"name":"test","services":{"web":{"image":%q}}}`, image), nil
		case has("ps"):
			return []byte(`[{"ID":"123456789abc"}]`), nil
		case has("container"):
			return []byte(`[{"ID":"123456789abc","Image":"current","Config":{"Image":"example.com/shop:latest","Labels":{"com.docker.compose.project":"test","com.docker.compose.service":"web","com.docker.compose.container-number":"1","com.docker.compose.config-hash":"hash"}},"State":{"Status":"running"}}]`), nil
		case has("image"):
			return []byte(`[{"ID":"current","Os":"linux","Architecture":"arm64"}]`), nil
		case has("pull"):
			pulled = true
			assert.Contains(t, string(call.Input), r.Digest)
			return nil, errors.New("denied: token-sentinel")
		default:
			t.Fatalf("unexpected operation: %v", call.Args)
		}
		return nil, nil
	}
	engine := Engine{Path: root, Docker: compose.Client{Host: "unix:///test", Run: run}}
	plan, err := engine.Preview(t.Context(), Request{Action: Redeploy, Deployment: d})
	require.NoError(t, err)
	assert.False(t, pulled)
	err = engine.Execute(t.Context(), plan, func(string) {})
	require.ErrorContains(t, err, "pull failed")
	assert.NotContains(t, err.Error(), "token-sentinel")
	assert.True(t, pulled)
	saved, err := store.Load(r.Target)
	require.NoError(t, err)
	assert.Equal(t, r, saved)
	history, err := store.Recent(d.Project, d.ID)
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "pull failed", history[0].Result)
	assert.NotContains(t, fmt.Sprint(history[0].Events), "token-sentinel")
	pending, err := store.Pending(d.Project)
	require.NoError(t, err)
	assert.False(t, pending)
}
