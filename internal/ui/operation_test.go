package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deploylog"
	"github.com/rasander/twice/internal/state"
)

func TestAllServicesRestartLog(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		return path
	}
	path := write("twice.yaml", fmt.Sprintf("version: 1\nstate_dir: %q\ndeployments: {shop/production: prod.yaml}", dir))
	write("prod.yaml", "project: prod\ncompose: [compose.yaml]\nrelease_services: [web]")
	write("compose.yaml", "services: {web: {image: example.com/shop}, redis: {image: redis}}")
	catalog, err := config.Load(path)
	require.NoError(t, err)
	d, ok := catalog.Find("shop/production")
	require.True(t, ok)
	started := make(chan struct{})
	resume := make(chan struct{})
	docker := compose.Client{Host: "unix:///test", Run: func(ctx context.Context, call compose.Invocation) ([]byte, error) {
		has := func(arg string) bool { return slices.Contains(call.Args, arg) }
		switch {
		case has("config"):
			return []byte(`{"name":"prod","services":{"web":{"image":"example.com/shop","environment":{"PASSWORD":"secret-sentinel"}},"redis":{"image":"redis"}}}`), nil
		case has("ps"):
			return []byte(`[{"ID":"111111111111"},{"ID":"222222222222"}]`), nil
		case has("container"):
			start := "2026-01-01T10:00:00Z"
			select {
			case <-resume:
				start = "2026-01-01T10:01:00Z"
			default:
			}
			return fmt.Appendf(nil, `[
   {"ID":"111111111111","Image":"current","Config":{"Image":"example.com/shop","Labels":{"com.docker.compose.project":"prod","com.docker.compose.service":"web","com.docker.compose.container-number":"1"}},"State":{"Status":"running","StartedAt":%q}},
   {"ID":"222222222222","Image":"other","Config":{"Image":"redis","Labels":{"com.docker.compose.project":"prod","com.docker.compose.service":"redis","com.docker.compose.container-number":"1"}},"State":{"Status":"running","StartedAt":%q}}
  ]`, start, start), nil
		case has("image"):
			return []byte(`[{"ID":"current"}]`), nil
		case has("restart"):
			close(started)
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte("Container prod-web-1 Started\nContainer prod-redis-1 Started\n"), nil
		default:
			return nil, fmt.Errorf("unexpected command %v", call.Args)
		}
	}}
	m := New(t.Context(), path)
	m.reload()
	m.Update(loaded{gen: m.gen, catalog: catalog, docker: docker})
	// Keep the full command on one line regardless of the host's temporary path.
	m.Update(tea.WindowSizeMsg{Width: 160 + len(dir), Height: 50})
	m.Update(inspected{gen: m.gen, status: m.engine.Read(t.Context(), d)})
	text := func() string { return ansi.Strip(m.View().Content) }
	press(m, "enter")
	press(m, "j")
	press(m, "enter")
	require.Equal(t, restart, m.screen)
	assert.Contains(t, text(), "All services · redis, web")
	cmd := press(m, "enter")
	require.NotNil(t, cmd)
	m.Update(cmd())
	require.Equal(t, confirm, m.screen)
	assert.Contains(t, text(), "Restart all services")
	assert.Contains(t, text(), "redis, web")
	press(m, "l")
	assert.Contains(t, text(), "config --format json")
	assert.NotContains(t, text(), "secret-sentinel")
	press(m, "q")
	require.Equal(t, confirm, m.screen)
	require.False(t, m.accept)
	press(m, "tab")
	beforeRestart := inspected{gen: m.gen, status: m.status[m.selected]}
	cmd = press(m, "enter")
	require.NotNil(t, cmd)
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("restart was not invoked")
	}
	m.Update(tick(time.Now()))
	require.Equal(t, applying, m.screen)
	assert.Contains(t, text(), "Deployment log")
	assert.Contains(t, text(), "restart --no-deps redis web")
	assert.NotContains(t, text(), "Restart complete")
	press(m, "q")
	assert.Equal(t, applying, m.screen)
	close(resume)
	select {
	case msg := <-done:
		m.Update(msg)
	case <-time.After(3 * time.Second):
		t.Fatal("restart never completed")
	}
	require.Equal(t, operationResult, m.screen)
	beforeRestart.status.Health = "stale"
	m.Update(beforeRestart)
	assert.NotEqual(t, "stale", m.status[m.selected].Health)
	assert.True(t, m.reading[m.selected], "a fresh scan should be in flight")
	assert.Contains(t, text(), "Verified · Restart complete")
	assert.Contains(t, text(), "exit 0")
	assert.Contains(t, text(), "Container prod-redis-1 Started")
	assert.NotContains(t, text(), "secret-sentinel")
	press(m, "q")
	require.Equal(t, overview, m.screen)
	cmd = press(m, "l")
	require.NotNil(t, cmd)
	m.Update(cmd())
	require.Equal(t, history, m.screen)
	assert.Contains(t, text(), "restart --no-deps redis web")
	assert.NotContains(t, text(), "secret-sentinel")
	press(m, "esc")
	assert.Equal(t, overview, m.screen)
}

func TestDeploymentLogScrollingAndHistory(t *testing.T) {
	m := dashboardModel(t)
	m.enter(applying)
	m.operation.log = new(deploylog.Log)
	m.follow = true
	for n := range 70 {
		m.operation.log.Add(deploylog.Command, fmt.Sprintf("docker step-%02d", n))
	}
	m.refreshOperation()
	assert.True(t, m.view.AtBottom())
	press(m, "k")
	require.False(t, m.follow)
	pos := m.view.YOffset()
	m.operation.log.Add(deploylog.Success, "exit 0")
	m.refreshOperation()
	assert.Equal(t, pos, m.view.YOffset())
	press(m, "f")
	assert.True(t, m.view.AtBottom())
	assert.Contains(t, ansi.Strip(m.View().Content), "exit 0")
	m.endOperation(context.Canceled)
	assert.Contains(t, ansi.Strip(m.View().Content), "Cancelled")
	m.enter(history)
	m.Update(historyLoaded{visit: m.visit, attempts: []state.Attempt{
		{Action: "Restart", Result: "verified", Events: []deploylog.Event{{Text: "newer"}}},
		{Action: "Deploy", Result: "pull failed", Events: []deploylog.Event{{Text: "older-command"}}},
	}})
	press(m, "left")
	assert.Contains(t, ansi.Strip(m.View().Content), "older-command")
	press(m, "right")
	assert.Contains(t, ansi.Strip(m.View().Content), "newer")
	assert.NotContains(t, ansi.Strip(m.View().Content), "older-command")
}
