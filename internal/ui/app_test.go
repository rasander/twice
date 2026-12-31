package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deployment"
	"github.com/rasander/twice/internal/registry"
	"github.com/rasander/twice/internal/state"
)

func TestReleaseDatesAndRunningStar(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.ReleaseServices = []string{"web"}
	s.Running, s.Digest = "1.37.0", "running"
	s.Saved = &state.Release{Tag: s.Running, Digest: s.Digest}
	m.status[m.selected] = s
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"1.38.0", "1.37.0", "stable"}})
	created := time.Date(2026, 1, 2, 14, 30, 0, 0, time.FixedZone("local", 3600))
	m.Update(resolved{visit: m.visit, tag: "1.37.0", image: registry.Metadata{Digest: "running", Created: created}})
	m.Update(resolved{visit: m.visit, tag: "stable", image: registry.Metadata{Digest: "running"}})
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "CREATED (UTC)")
	assert.Contains(t, text(), "2026-01-02 13:30")
	assert.Contains(t, text(), "★ 1.37.0")
	assert.Contains(t, text(), "›   1.38.0")
	assert.Equal(t, 1, strings.Count(text(), "★"))
	assert.Regexp(t, `stable +—`, text())
	press(m, "j")
	assert.Contains(t, text(), "› ★ 1.37.0")
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 16})
	assert.Contains(t, text(), "2026-01-02 13:30")
	for line := range strings.SplitSeq(text(), "\n") {
		assert.LessOrEqual(t, ansi.StringWidth(line), 48)
	}
	m.Update(resolved{visit: m.visit, tag: "1.37.0", image: registry.Metadata{Digest: "moved"}})
	assert.NotContains(t, text(), "★")
}

func TestMetadataLoadingFollowsVisibleTags(t *testing.T) {
	m := dashboardModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	openPicker(t, m)
	var tags []string
	for i := range 100 {
		tags = append(tags, fmt.Sprintf("v%d", i))
	}
	m.Update(listed{visit: m.visit, tags: tags})
	require.Len(t, m.loading, 3)
	assert.Contains(t, m.loading, "v0")
	for tag := range m.loading {
		m.Update(resolved{visit: m.visit, tag: tag})
	}
	m.loadVisibleImages()
	assert.Len(t, m.loading, 1)
	assert.Contains(t, m.loading, "v3")
	press(m, "pgdown")
	m.loadVisibleImages()
	assert.Contains(t, m.loading, "v8")
	previous := m.visit
	press(m, "r")
	m.Update(resolved{visit: previous, tag: "v8", image: registry.Metadata{Digest: "stale"}})
	assert.Empty(t, m.images)
}

func TestDashboardNavigation(t *testing.T) {
	m := dashboardModel(t)
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "PRODUCTION")
	press(m, "j")
	assert.Equal(t, "shop/staging", m.selected)
	press(m, "/")
	for _, c := range "nomatch" {
		press(m, string(c))
	}
	assert.Contains(t, text(), "No matches")
	press(m, "esc")
	press(m, "?")
	assert.Contains(t, text(), "37signals")
	press(m, "esc")
	press(m, "i")
	assert.Contains(t, text(), "shop-production")
	press(m, "esc")
	for _, w := range []int{32, 48, 80, 120} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		for line := range strings.SplitSeq(text(), "\n") {
			assert.LessOrEqual(t, ansi.StringWidth(line), w)
		}
	}
}

func TestQBacksOutToDeploymentListBeforeQuitting(t *testing.T) {
	m := dashboardModel(t)
	press(m, "j")
	press(m, "enter")
	press(m, "a")
	press(m, "r")
	require.Equal(t, restart, m.screen)

	for _, want := range []screen{actions, overview, dashboard} {
		press(m, "q")
		require.Equal(t, want, m.screen)
		assert.Equal(t, "shop/staging", m.selected)
	}
	quit := press(m, "q")
	require.NotNil(t, quit)
	assert.IsType(t, tea.QuitMsg{}, quit())
}

func TestQDuringFilteringAndConfirmation(t *testing.T) {
	m := dashboardModel(t)
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"qa"}})
	press(m, "/")
	press(m, "q")
	require.Equal(t, "q", m.tagFilter)
	press(m, "enter")
	press(m, "q")
	assert.Empty(t, m.tagFilter)
	require.Equal(t, releases, m.screen)

	press(m, "enter")
	require.Equal(t, preview, m.screen)
	m.Update(planned{visit: m.visit, plan: deployment.Plan{Target: m.status[m.selected]}})
	press(m, "tab")
	require.True(t, m.accept)
	press(m, "q")
	require.Equal(t, releases, m.screen)
	press(m, "q")
	assert.Equal(t, overview, m.screen)
}

func TestQOnSmallTerminalAndDuringApply(t *testing.T) {
	m := dashboardModel(t)
	press(m, "enter")
	press(m, "g")
	stream := m.page
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 10})
	assert.Contains(t, m.View().Content, "q back")
	press(m, "q")
	assert.Equal(t, overview, m.screen)
	assert.ErrorIs(t, stream.Err(), context.Canceled)

	m.enter(applying)
	assert.Nil(t, press(m, "q"))
	assert.Equal(t, applying, m.screen)
	assert.NoError(t, m.page.Err())
}

func TestIgnoreStaleResults(t *testing.T) {
	m := dashboardModel(t)
	openPicker(t, m)
	first := m.visit
	press(m, "esc")
	require.Equal(t, overview, m.screen)
	press(m, "esc")
	press(m, "j")
	openPicker(t, m)
	m.Update(listed{visit: first, tags: []string{"wrong"}})
	assert.Empty(t, m.tags)
	m.Update(listed{visit: m.visit, tags: []string{"v1.10.0", "v1.9.0"}})
	press(m, "j")
	assert.Equal(t, "v1.9.0", m.tag)
	press(m, "a")
	assert.Contains(t, ansi.Strip(m.View().Content), "Restart")
	press(m, "esc")
	press(m, "R")
	m.Update(inspected{gen: m.gen - 1, status: deployment.Status{Deployment: config.Deployment{ID: "wrong"}}})
	assert.Empty(t, m.status)
}

func TestCancelIsDefault(t *testing.T) {
	m := dashboardModel(t)
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"v1.1.0"}})
	press(m, "enter")
	require.Equal(t, preview, m.screen)
	m.Update(planned{visit: m.visit, plan: deployment.Plan{Request: deployment.Request{Action: deployment.Deploy}, Target: m.status[m.selected]}})
	require.Equal(t, confirm, m.screen)
	assert.False(t, m.accept)
	press(m, "enter")
	assert.Equal(t, releases, m.screen)
	assert.Equal(t, "Cancelled", m.notice)
}

func TestFirstReleaseIsSelectedInTheDashboard(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.Instances, s.Health, s.Running = nil, "absent", "—"
	s.Model.Declared = "untagged"
	s.Model.Services = map[string]compose.Service{"redis": {Image: "redis:7-alpine"}}
	m.status[m.selected] = s
	press(m, "enter")
	require.Equal(t, overview, m.screen)
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "No containers yet")
	assert.Contains(t, text, "redis:7-alpine")
	assert.NotContains(t, text, "Choose first release")
	press(m, "enter")
	m.Update(listed{visit: m.visit, tags: []string{"1.38.0", "1.37.0"}})
	assert.Contains(t, ansi.Strip(m.View().Content), "Choose first release")
	press(m, "j")
	require.Equal(t, "1.37.0", m.tag)
	require.NotNil(t, press(m, "enter"))
	require.Equal(t, preview, m.screen)
	m.Update(planned{visit: m.visit, plan: deployment.Plan{
		Target: s, Tag: m.tag, Services: s.ReleaseServices, Dependencies: []string{"redis"},
		Request: deployment.Request{Action: deployment.Deploy},
	}})
	text = ansi.Strip(m.View().Content)
	assert.Contains(t, text, "First deploy")
	assert.Contains(t, text, "redis:7-alpine")
	assert.Contains(t, text, "1.37.0")
	press(m, "enter")
	assert.Equal(t, "Cancelled", m.notice)
}

func TestReloadRepairAndRemoval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "twice.yaml")
	write := func(content string) { require.NoError(t, os.WriteFile(path, []byte(content), 0600)) }
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "unix:///test")
	m := New(t.Context(), path)
	reload := func() { m.Update(m.reload()()) }
	reload()
	assert.NotEmpty(t, m.failure)
	write("version: 1\ndeployments: {shop/staging: settings.yaml}")
	reload()
	require.Empty(t, m.failure)
	assert.Contains(t, m.status["shop/staging"].Issue, "settings.yaml")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("project: shop-staging\ncompose: [base.yaml]\nrelease_services: [web]\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "base.yaml"), []byte("services: {}"), 0600))
	reload()
	assert.Empty(t, m.status[m.selected].Issue)
	assert.Equal(t, "shop/staging", m.selected)
	press(m, "enter")
	reload()
	assert.Equal(t, overview, m.screen)
	assert.Equal(t, "shop/staging", m.selected)
	write("version: 1\ndeployments: {}")
	reload()
	assert.Empty(t, m.selected)
	assert.Equal(t, dashboard, m.screen)
	assert.Contains(t, ansi.Strip(m.View().Content), "No deployments")
}

func TestLogTail(t *testing.T) {
	m := dashboardModel(t)
	m.enter(logs)
	m.lines = &logBuffer{}
	_, err := m.lines.Write([]byte("dropped\n" + strings.Repeat("x", 130*1024) + "\n\x1b[31mlast line\x1b[0m\n"))
	require.NoError(t, err)
	m.refreshLogs()
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "last line")
	assert.NotContains(t, text, "dropped")
}

func TestPausedLogsKeepTheVisibleLines(t *testing.T) {
	m := dashboardModel(t)
	m.openLogs("")
	_, err := m.lines.Write([]byte("original line\n"))
	require.NoError(t, err)
	m.Update(tick(time.Now()))
	press(m, "f")
	_, err = m.lines.Write([]byte(strings.Repeat("x", 130*1024) + "\nnew line\n"))
	require.NoError(t, err)
	m.Update(tick(time.Now()))
	assert.Contains(t, m.view.View(), "original line")
	press(m, "f")
	m.Update(tick(time.Now()))
	assert.Contains(t, m.view.View(), "new line")
}

func TestStatsRecoverAndClearWhenStopped(t *testing.T) {
	m := dashboardModel(t)
	press(m, "s")
	m.Update(measured{visit: m.visit, err: context.DeadlineExceeded})
	assert.Contains(t, m.View().Content, context.DeadlineExceeded.Error())
	m.Update(measured{visit: m.visit, metrics: []compose.Stat{{ID: "web-1", CPUPerc: "2.1%"}}})
	assert.NotContains(t, m.View().Content, context.DeadlineExceeded.Error())
	assert.Contains(t, m.View().Content, "2.1%")
	s := m.status[m.selected]
	s.Instances[0].Status = "exited"
	m.Update(inspected{gen: m.gen, status: s})
	assert.NotContains(t, m.View().Content, "2.1%")
}

// Helpers

func openPicker(t *testing.T, m *Model) {
	t.Helper()
	press(m, "enter")
	require.Equal(t, overview, m.screen)
	press(m, "enter")
	require.Equal(t, releases, m.screen)
}

func dashboardModel(t *testing.T) *Model {
	t.Helper()
	m := New(t.Context(), "../../examples/twice.yaml")
	m.root = context.Background()
	m.reload()
	c, err := config.Load("../../examples/twice.yaml")
	require.NoError(t, err)
	m.Update(loaded{gen: m.gen, catalog: c})
	for _, d := range c.Deployments {
		s := deployment.Status{Deployment: d, Model: compose.Model{Repository: "example.com/shop", Services: map[string]compose.Service{"web": {}, "worker": {}, "redis": {}}}, Health: "running", Running: "v1", Instances: []compose.Instance{{ID: "web-1", Service: "web", Index: 1, Status: "running"}}}
		m.Update(inspected{gen: m.gen, status: s})
	}
	return m
}

func press(m *Model, key string) tea.Cmd {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "left": tea.KeyLeft, "right": tea.KeyRight}
	code, ok := codes[key]
	msg := tea.KeyPressMsg{Code: code}
	if !ok {
		msg.Text = key
		msg.Code = []rune(key)[0]
	}
	_, cmd := m.Update(msg)
	return cmd
}
