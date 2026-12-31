package compose

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/deploylog"
)

func TestTraceIncludesCommandAndProgressBeforeExit(t *testing.T) {
	log := new(deploylog.Log)
	trace := traceCommand(log, Invocation{
		Dir:  "/my app",
		Args: []string{"--host", "unix:///docker.sock", "compose", "-f", "/my app/it's.yaml", "restart", "--no-deps", "worker"},
	}, "compose restart")
	_, err := trace.Write([]byte(" Container test-worker-1 Rest"))
	require.NoError(t, err)
	_, err = trace.Write([]byte("arting\r\nsecret-sentinel\n"))
	require.NoError(t, err)
	events, version := log.Snapshot(0)
	require.Len(t, events, 3)
	assert.Equal(t, "cwd  '/my app'", events[0].Text)
	assert.Equal(t, deploylog.Command, events[1].Kind)
	assert.Equal(t, `docker --host unix:///docker.sock compose -f '/my app/it'\''s.yaml' restart --no-deps worker`, events[1].Text)
	assert.Equal(t, "Container test-worker-1 Restarting", events[2].Text)
	trace.finish(t.Context(), nil)
	events, _ = log.Snapshot(version)
	require.Len(t, events, 4)
	assert.Equal(t, deploylog.Success, events[3].Kind)
	assert.Contains(t, events[3].Text, "exit 0")
}

func TestTraceFailureAndSensitiveOutput(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
echo "Container demo-web-1 Starting" >&2
echo "token=secret-sentinel"
echo "error: container demo-web-1 is unhealthy - secret-sentinel" >&2
exit 42
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700))
	t.Setenv("PATH", dir)
	d := project()
	d.Compose = []string{filepath.Join(dir, "compose.yaml")}
	c := Client{Host: "unix:///example", Log: new(deploylog.Log)}
	err := c.Restart(t.Context(), d, []string{"web"})
	require.Error(t, err)
	events, _ := c.Log.Snapshot(0)
	require.Len(t, events, 4)
	assert.Contains(t, events[1].Text, "restart --no-deps web")
	assert.Equal(t, "Container demo-web-1 Starting", events[2].Text)
	assert.Equal(t, deploylog.Failure, events[3].Kind)
	assert.Contains(t, events[3].Text, "exit 42")
	assert.Contains(t, events[3].Text, "health check failed")
	for _, event := range events {
		assert.NotContains(t, event.Text, "secret-sentinel")
	}
}

func TestTraceOmitsConfigInspectionAndNonImageInput(t *testing.T) {
	sensitive := []byte(`{"services":{"web":{"environment":{"TOKEN":"secret-sentinel"}}} }`)
	c := Client{Host: "unix:///test", Log: new(deploylog.Log), Run: func(context.Context, Invocation) ([]byte, error) { return sensitive, nil }}
	for _, op := range []string{"config", "ps", "inspect"} {
		data, err := c.invoke(t.Context(), "", sensitive, op, op)
		require.NoError(t, err)
		assert.Equal(t, sensitive, data)
	}
	safe := Override(map[string]string{"web": "ghcr.io/example/shop@sha256:" + strings.Repeat("a", 64)})
	require.NoError(t, c.Pull(t.Context(), project(), safe, false))
	events, _ := c.Log.Snapshot(0)
	var text strings.Builder
	for _, e := range events {
		text.WriteString(e.Text)
	}
	assert.NotContains(t, text.String(), "secret-sentinel")
	assert.Contains(t, text.String(), string(safe))
	assert.Contains(t, text.String(), "-f - pull --policy always web worker")
}

func TestTraceCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := Client{Host: "unix:///test", Log: new(deploylog.Log), Run: func(context.Context, Invocation) ([]byte, error) { cancel(); return nil, context.Canceled }}
	require.ErrorIs(t, c.Restart(ctx, project(), []string{"worker"}), context.Canceled)
	events, _ := c.Log.Snapshot(0)
	require.NotEmpty(t, events)
	assert.Contains(t, events[len(events)-1].Text, "cancelled")
}
