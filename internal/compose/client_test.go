package compose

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

	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deploylog"
)

func TestComposeScopeAndRedaction(t *testing.T) {
	d := project()
	c := Client{Host: "unix:///example", Run: func(ctx context.Context, call Invocation) ([]byte, error) {
		assert.Equal(t, "/tmp/my app", call.Dir)
		assert.Equal(t, []string{"--host", "unix:///example", "compose", "--ansi", "never", "-p", "app-prod", "-f", d.Compose[0], "-f", d.Compose[1], "-f", "-", "config", "--format", "json"}, call.Args)
		assert.Equal(t, "override", string(call.Input))
		return nil, errors.New("secret-sentinel")
	}}
	_, err := c.Config(t.Context(), d, []byte("override"))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-sentinel")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.Config(ctx, d, []byte("override"))
	assert.ErrorIs(t, err, context.Canceled)
	t.Setenv("COMPOSE_REMOVE_ORPHANS", "true")
	t.Setenv("DOCKER_CONTEXT", "unexpected")
	i := Instance{ID: "123456789abc", Service: "web", Index: 2}
	cmd := c.Console(t.Context(), d, i)
	assert.Contains(t, cmd.Env, "COMPOSE_REMOVE_ORPHANS=false")
	assert.NotContains(t, cmd.Env, "DOCKER_CONTEXT=unexpected")
	assert.Equal(t, []string{"docker", "--host", c.Host, "exec", "-it", i.ID, "tool", "a b"}, cmd.Args)
	i.Service = "redis"
	assert.Equal(t, []string{"sh"}, i.ConsoleCommand(d))
}

func TestRefuseRemoteDocker(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "ssh://remote")
	_, err := Local(t.Context())
	require.ErrorContains(t, err, "local")
}

func TestFollowIncludesBothStreamsOnlyInApplicationLogs(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'app output'\necho 'app error' >&2\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700))
	t.Setenv("PATH", dir)
	d := project()
	d.Compose = []string{filepath.Join(dir, "compose.yaml")}
	client := Client{Host: "unix:///test", Log: new(deploylog.Log)}
	var out strings.Builder
	require.NoError(t, client.Follow(t.Context(), d, "web", &out))
	assert.Contains(t, out.String(), "app output")
	assert.Contains(t, out.String(), "app error")
	events, _ := client.Log.Snapshot(0)
	assert.Empty(t, events)
}

func TestConfigValidation(t *testing.T) {
	d := project()
	body := ""
	c := Client{Host: "unix:///test", Run: func(_ context.Context, _ Invocation) ([]byte, error) { return []byte(body), nil }}
	for _, bad := range []string{"{", `{"name":"elsewhere"}`, `{"name":"app-prod","services":{"web":{"build":{}}}}`, `{"name":"app-prod","services":{"web":{"image":"redis:7"},"worker":{"image":"alpine:3"}}}`} {
		body = bad
		_, err := c.Config(t.Context(), d, nil)
		assert.Error(t, err)
	}
	body = `{"name":"app-prod","services":{"web":{"image":"test.example/app:v2"},"worker":{"image":"test.example/app:v1"}}}`
	model, err := c.Config(t.Context(), d, nil)
	require.NoError(t, err)
	assert.Equal(t, "mixed", model.Declared)
	assert.Equal(t, "test.example/app", model.Repository)
	body = strings.Replace(body, `"web":{`, `"web":{"environment":{"TOKEN":"secret"},`, 1)
	_, err = c.Candidate(t.Context(), d, model, "test.example/app:v3")
	assert.ErrorContains(t, err, "other Compose settings")
}

func TestConfigMountTargets(t *testing.T) {
	raw := `{"name":"shop","configs":{"settings":{"file":"/host/config"}},"services":{
		"web":{"image":"busybox","configs":[
			{"source":"settings"},{"source":"settings","target":"app/config"},
			{"source":"settings","target":"/etc/config"}
		]}}}`
	c := Client{Host: "unix:///test", Run: func(context.Context, Invocation) ([]byte, error) {
		return []byte(raw), nil
	}}
	d := config.Deployment{Project: "shop", Compose: []string{"compose.yaml"}, ReleaseServices: []string{"web"}}
	m, err := c.Config(t.Context(), d, nil)
	require.NoError(t, err)
	mounts := m.Storage("web")
	require.Len(t, mounts, 3)
	assert.Equal(t, "/settings", mounts[0].Target)
	assert.Equal(t, "/app/config", mounts[1].Target)
	assert.Equal(t, "/etc/config", mounts[2].Target)
}

func TestReplicaInspection(t *testing.T) {
	d := project()
	projectName := d.Project
	id := "aaaaaaaabbbb"
	c := Client{Host: "unix:///test", Run: func(_ context.Context, call Invocation) ([]byte, error) {
		if slices.Contains(call.Args, "ps") {
			return fmt.Appendf(nil, "{\"ID\":%q}\n{\"ID\":\"aaaaaaaacccc\"}\n", id), nil
		}
		return fmt.Appendf(nil, `[{"Id":"aaaaaaaabbbb","Config":{"Labels":{"com.docker.compose.project":"%s","com.docker.compose.service":"web","com.docker.compose.container-number":"2"}},"State":{"Status":"running","Health":{"Status":"healthy"}}},{"Id":"aaaaaaaacccc","Config":{"Labels":{"com.docker.compose.project":"app-prod","com.docker.compose.oneoff":"True"}}}]`, projectName), nil
	}}
	items, err := c.Instances(t.Context(), d)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "web #2", items[0].Label())
	assert.True(t, items[0].Ready())
	id = "aaaaaaaadddd"
	_, err = c.Instances(t.Context(), d)
	assert.ErrorContains(t, err, "identity")
	id = "aaaaaaaabbbb"
	projectName = "wrong"
	_, err = c.Instances(t.Context(), d)
	assert.ErrorContains(t, err, "identity")
}

func TestImageVolumeCannotHideAnOperatorMount(t *testing.T) {
	name := strings.Repeat("a", 64)
	labels := `{"com.docker.volume.anonymous":""}`
	c := Client{Host: "unix:///test", Run: func(_ context.Context, call Invocation) ([]byte, error) {
		assert.Equal(t, []string{"volume", "inspect", "--format", "{{json .Labels}}", name}, call.Args[2:])
		return []byte(labels), nil
	}}
	assert.True(t, c.anonymousVolume(t.Context(), name))
	assert.False(t, c.anonymousVolume(t.Context(), "uploads"))
	labels = `{"com.docker.compose.volume":"uploads"}`
	assert.False(t, c.anonymousVolume(t.Context(), name))
	labels = `malformed`
	assert.False(t, c.anonymousVolume(t.Context(), name))
}

// Helpers

func project() config.Deployment {
	return config.Deployment{Project: "app-prod", ReleaseServices: []string{"web", "worker"}, Compose: []string{"/tmp/my app/base.yaml", "/tmp/override.yaml"}, Console: []string{"tool", "a b"}, WaitTimeout: time.Minute}
}
