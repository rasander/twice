package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/registry"
	"github.com/rasander/twice/internal/state"
)

type countingRegistry struct {
	registry.Registry
	requests int
}

func (r *countingRegistry) Tags(context.Context, string, bool) ([]string, error) {
	r.requests++
	return []string{"v1.1.0", "v1.0.0"}, nil
}

func TestOverviewLoadsLocalStatsBeforeRegistry(t *testing.T) {
	m := overviewModel(t)
	r := &countingRegistry{}
	m.engine.Registry = r
	m.engine.Docker = compose.Client{Host: "unix:///test", Run: func(_ context.Context, call compose.Invocation) ([]byte, error) {
		assert.Contains(t, call.Args, "stats")
		assert.NotContains(t, call.Args, "worker1")
		return []byte(`[
			{"ID":"web2","CPUPerc":"4%","MemUsage":"1MiB / 4GiB"},
			{"ID":"web1","CPUPerc":"3%","MemUsage":"512KiB / 4GiB"},
			{"ID":"redis1","CPUPerc":"2%","MemUsage":"2MiB / 4GiB"}
		]`), nil
	}}
	cmd := press(m, "enter")
	require.Equal(t, overview, m.screen)
	require.NotNil(t, cmd)
	m.Update(cmd())
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "Components")
	assert.Contains(t, text, "3/4")
	assert.Contains(t, text, "9.0%")
	assert.Contains(t, text, "3.5 MiB")
	assert.Regexp(t, `web #2.*healthy.*4%.*1MiB`, text)
	assert.Regexp(t, `worker #1.*exited.*—.*—`, text)
	assert.Contains(t, text, "redis:7-alpine")
	assert.Contains(t, text, "› Release")
	assert.Contains(t, text, "Restart")
	assert.NotContains(t, text, "CREATED (UTC)")
	require.Zero(t, r.requests)

	press(m, "j")
	press(m, "enter")
	require.Equal(t, restart, m.screen)
	assert.Contains(t, ansi.Strip(m.View().Content), "All services · redis, web, worker")
	assert.Contains(t, ansi.Strip(m.View().Content), "All release services")
	press(m, "esc")
	require.Equal(t, overview, m.screen)
	require.Zero(t, r.requests)
	press(m, "k")
	cmd = press(m, "enter")
	require.Equal(t, releases, m.screen)
	require.NotNil(t, cmd)
	m.Update(cmd())
	assert.Equal(t, 1, r.requests)
	press(m, "esc")
	require.Equal(t, overview, m.screen)
	press(m, "esc")
	require.Equal(t, dashboard, m.screen)
	assert.Equal(t, "shop/production", m.selected)
}

func TestComponentActionsMatchTheSelectedReplica(t *testing.T) {
	m := overviewModel(t)
	press(m, "enter")
	press(m, "tab")
	press(m, "j")
	press(m, "enter")
	require.Equal(t, componentActions, m.screen)
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "Console · web #2")
	assert.Contains(t, text, "Logs · web")
	assert.Contains(t, text, "Restart · web (all replicas)")
	assert.NotContains(t, text, "Release")
	press(m, "g")
	assert.Equal(t, logs, m.screen)
	assert.Equal(t, "web", m.logService)
	press(m, "esc")
	require.Equal(t, overview, m.screen)
	assert.Equal(t, "web2", m.componentID)
	press(m, "j")
	press(m, "enter")
	text = ansi.Strip(m.View().Content)
	assert.NotContains(t, text, "Console")
	assert.Contains(t, text, "Logs · worker")
	press(m, "esc")
	press(m, "j")
	press(m, "enter")
	text = ansi.Strip(m.View().Content)
	assert.Contains(t, text, "Console · redis #1")
	assert.Contains(t, text, "Restart · redis (all replicas)")

	replaced := m.status[m.selected]
	replaced.Instances[0].ID = "replacement"
	m.Update(inspected{gen: m.gen, status: replaced})
	assert.Equal(t, overview, m.screen)
	assert.False(t, m.componentFocus)
	assert.Contains(t, m.notice, "Component changed")
}

func TestMenuRefreshPreservesTarget(t *testing.T) {
	m := overviewModel(t)
	press(m, "enter")
	press(m, "c")
	press(m, "j")
	require.Equal(t, console, m.screen)
	text := func() string { return ansi.Strip(m.View().Content) }
	require.Contains(t, text(), "› web #2")
	s := m.status[m.selected]
	s.Instances[1].Status = "exited"
	m.Update(inspected{gen: m.gen, status: s})
	assert.Contains(t, text(), "› web #2")
	s.Instances[2].ID = "replacement"
	m.Update(inspected{gen: m.gen, status: s})
	assert.Equal(t, overview, m.screen)
	assert.Contains(t, m.notice, "changed")
}

func TestBothDashboardsCountMissingServices(t *testing.T) {
	m := dashboardModel(t)
	assert.Contains(t, ansi.Strip(m.View().Content), "1/3")
	press(m, "enter")
	assert.Contains(t, ansi.Strip(m.View().Content), "1/3")
}

func TestCompletedJobCountsAsReadyOnBothDashboards(t *testing.T) {
	m := overviewModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	s := m.status[m.selected]
	s.Model.Services["web"] = compose.Service{Depends: map[string]compose.Dependency{
		"migrate": {Condition: "service_completed_successfully"},
	}}
	s.Model.Services["migrate"] = compose.Service{}
	s.Instances = append(s.Instances, compose.Instance{ID: "job1", Index: 1, Service: "migrate", Status: "exited"})
	m.status[m.selected] = s
	assert.Contains(t, ansi.Strip(m.View().Content), "4/5")
	press(m, "enter")
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "4/5")
	assert.Regexp(t, `migrate #1.*completed`, text)
	assert.Regexp(t, `worker #1.*exited`, text)
}

func TestOverviewFitsTheTerminal(t *testing.T) {
	m := overviewModel(t)
	press(m, "enter")
	for _, size := range []tea.WindowSizeMsg{{Width: 48, Height: 14}, {Width: 68, Height: 20}, {Width: 80, Height: 24}, {Width: 120, Height: 36}} {
		m.Update(size)
		text := ansi.Strip(m.View().Content)
		assert.Contains(t, text, "Components")
		assert.Contains(t, text, "Actions")
		assert.Contains(t, text, "Restart")
		lines := strings.Split(text, "\n")
		assert.Len(t, lines, size.Height)
		for _, line := range lines {
			assert.LessOrEqual(t, ansi.StringWidth(line), size.Width)
		}
		press(m, "tab")
		press(m, "pgdown")
		assert.Contains(t, ansi.Strip(m.View().Content), "› redis #1")
		press(m, "tab")
	}
}

func TestDeploymentAndComponentTimes(t *testing.T) {
	m := overviewModel(t)
	s := m.status[m.selected]
	when := time.Date(2026, 6, 9, 14, 15, 0, 0, time.UTC)
	s.Saved = &state.Release{VerifiedAt: when}
	s.Instances[0].CreatedAt = when.Add(-24 * time.Hour)
	s.Instances[0].StartedAt = time.Now().Add(-65 * time.Minute)
	s.Instances[1].CreatedAt = when.Add(-time.Minute)
	s.Instances[1].StartedAt = time.Now().Add(-5 * time.Minute)
	s.Instances[3].CreatedAt = when
	s.Instances[3].StartedAt = when
	m.status[s.ID] = s
	press(m, "enter")
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "Last deploy (UTC) 2026-06-09 14:15")
	assert.Regexp(t, `redis #1.*06-08 14:15 +1h 5m`, text())
	assert.Regexp(t, `web #1.*06-09 14:14 +5m`, text())
	assert.Regexp(t, `worker #1.*06-09 14:15 +—`, text())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	assert.Contains(t, text(), "2026-06-08 14:15")
	assert.Contains(t, text(), "2026-06-09 14:14")
	assert.Contains(t, m.details(s), "Deployed (UTC) 2026-06-08 14:15")
}

// Helpers

func overviewModel(t *testing.T) *Model {
	t.Helper()
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.Instances = []compose.Instance{
		{ID: "redis1", Service: "redis", Index: 1, Ref: "redis:7-alpine", Status: "running"},
		{ID: "web1", Service: "web", Index: 1, Ref: "example.com/shop:v1", Status: "running"},
		{ID: "web2", Service: "web", Index: 2, Ref: "example.com/shop:v1", Status: "running", Health: "healthy"},
		{ID: "worker1", Service: "worker", Index: 1, Ref: "example.com/shop:v1", Status: "exited"},
	}
	m.status[m.selected] = s
	return m
}
