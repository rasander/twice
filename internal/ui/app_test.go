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
	m.Update(resolved{visit: m.visit, tag: "1.38.0", image: registry.Metadata{Digest: "newer", Created: created.Add(time.Hour)}})
	m.Update(resolved{visit: m.visit, tag: "1.37.0", image: registry.Metadata{Digest: "running", Created: created}})
	m.Update(resolved{visit: m.visit, tag: "stable", image: registry.Metadata{Digest: "running"}})
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "CREATED (UTC)")
	assert.Contains(t, text(), "2026-01-02 13:30")
	assert.Contains(t, text(), "★ 1.37.0")
	assert.Contains(t, text(), "›   1.38.0")
	assert.Equal(t, 1, strings.Count(text(), "★"))
	assert.Contains(t, text(), "ALIASES")
	assert.Regexp(t, `1\.37\.0 +stable +2026-01-02 13:30`, text())
	assert.Contains(t, text(), "2 releases · 3 tags")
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

func TestMetadataLoadingReachesTheNewestOffscreenTag(t *testing.T) {
	m := dashboardModel(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	openPicker(t, m)
	var tags []string
	for i := range 100 {
		tags = append(tags, fmt.Sprintf("v%d", i))
	}
	m.Update(listed{visit: m.visit, tags: tags})
	require.Len(t, m.loading, 6)
	assert.Contains(t, m.loading, "v0")
	for len(m.tagScan.Images) < len(tags) {
		require.NotEmpty(t, m.loading)
		require.LessOrEqual(t, len(m.loading), 6)
		for tag := range m.loading {
			created := time.Unix(1, 0)
			if tag == "v99" {
				created = created.Add(time.Hour)
			}
			m.Update(resolved{visit: m.visit, tag: tag, image: registry.Metadata{Digest: tag, Created: created}})
			break
		}
	}
	assert.Empty(t, m.loading)
	assert.Equal(t, "v99", m.tag)
	assert.Contains(t, ansi.Strip(m.View().Content), "›   v99")
	previous := m.visit
	press(m, "r")
	m.Update(resolved{visit: previous, tag: "v8", image: registry.Metadata{Digest: "stale"}})
	assert.Empty(t, m.tagScan.Images)
}

func TestAliasSelectionSurvivesReorderingAndFiltering(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.ReleaseServices = []string{"web"}
	s.Running, s.Digest = "latest", "a"
	s.Saved = &state.Release{Tag: "latest", Digest: "a"}
	s.Model.Declared = "main"
	m.status[m.selected] = s
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"v2.0.0", "latest", "main", "build-42"}})
	press(m, "j")
	require.Equal(t, "latest", m.tag)
	for _, tag := range []string{"latest", "v2.0.0", "main"} {
		m.Update(resolved{visit: m.visit, tag: tag, image: registry.Metadata{Digest: "a", Created: time.Unix(10, 0)}})
	}
	m.Update(resolved{visit: m.visit, tag: "build-42", image: registry.Metadata{Digest: "b", Created: time.Unix(20, 0)}})
	text := func() string { return ansi.Strip(m.View().Content) }
	require.Len(t, m.releaseRows, 2)
	assert.Equal(t, "build-42", m.releaseRows[0].Tags[0])
	assert.Equal(t, "latest", m.tag)
	assert.Contains(t, text(), "› ★ v2.0.0")
	assert.Contains(t, text(), "latest, main")
	assert.Contains(t, text(), "Enter previews latest")
	assert.Contains(t, m.releaseHint(s, m.releaseRows[1], 100), "YAML · saved")
	press(m, "right")
	assert.Equal(t, "main", m.tag)
	press(m, "right")
	assert.Equal(t, "v2.0.0", m.tag)
	press(m, "left")
	assert.Equal(t, "main", m.tag)
	press(m, "/")
	for _, c := range "latest" {
		press(m, string(c))
	}
	press(m, "enter")
	assert.Equal(t, "latest", m.tag)
	assert.NotContains(t, text(), "build-42")
	assert.Contains(t, text(), "1 matching release")
	assert.Contains(t, text(), "latest, main")
	assert.Equal(t, "a", m.tagScan.Images[m.tag].Digest)
	press(m, "enter")
	assert.Equal(t, preview, m.screen)
}

func TestMetadataPrioritizesSelectionAndRunningTag(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.Running = "v10"
	m.status[s.ID] = s
	openPicker(t, m)
	tags := []string{"v0", "v1", "v2", "v3", "v4", "v5", "v6", "v7", "v8", "v9", "v10", "latest"}
	m.Update(listed{visit: m.visit, tags: tags})
	assert.Contains(t, m.loading, "v10")
	assert.Contains(t, m.loading, "latest")
	assert.NotContains(t, m.loading, "v8")
	press(m, "pgdown")
	m.Update(resolved{visit: m.visit, tag: "v0"})
	assert.Contains(t, m.loading, "v8")
}

func TestPickerDisplaysCachedRowsAndChecksOnlyScheduledTags(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.ReleaseServices = []string{"web"}
	s.Running, s.Digest = "latest", "a"
	m.status[m.selected] = s
	openPicker(t, m)
	tags := []string{"v1.0.0", "latest", "v2.0.0", "v0.9.0"}
	scan := registry.Scan{
		Images: map[string]registry.Metadata{
			"v1.0.0": {Digest: "a", Created: time.Unix(2, 0)},
			"latest": {Digest: "a", Created: time.Unix(2, 0)},
			"v2.0.0": {Digest: "b", Created: time.Unix(3, 0)},
			"v0.9.0": {Digest: "c", Created: time.Unix(1, 0)},
		},
		Pending: map[string]bool{"latest": true, "v1.0.0": true}, Checked: map[string]bool{},
	}
	m.Update(listed{visit: m.visit, tags: tags, scan: scan})
	text := func() string { return ansi.Strip(m.View().Content) }
	require.Len(t, m.releaseRows, 3)
	assert.Equal(t, "v2.0.0", m.tag)
	assert.Contains(t, text(), "2 cached · 2 pending")
	assert.NotContains(t, text(), "★")
	assert.Equal(t, map[string]bool{"latest": true, "v1.0.0": true}, m.loading)
	press(m, "pgdown")
	require.Equal(t, "v0.9.0", m.tag)
	m.Update(resolved{visit: m.visit, tag: "latest", image: scan.Images["v2.0.0"], also: []string{"v2.0.0"}})
	assert.Contains(t, m.loading, "v2.0.0")
	assert.NotContains(t, m.loading, "v0.9.0")
	m.Update(resolved{visit: m.visit, tag: "v1.0.0", image: scan.Images["v1.0.0"]})
	m.Update(resolved{visit: m.visit, tag: "v2.0.0", image: scan.Images["v2.0.0"]})
	assert.Empty(t, m.loading)
	assert.Equal(t, "v0.9.0", m.tag)
	assert.Contains(t, text(), "4 tags · 1 cached")
	assert.NotContains(t, text(), "★")
	assert.Regexp(t, `v2\.0\.0 +latest`, text())
}

func TestFailedRunningTagLosesStarButKeepsCachedMetadata(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.ReleaseServices = []string{"web"}
	s.Running, s.Digest = "main", "a"
	m.status[m.selected] = s
	openPicker(t, m)
	scan := registry.Uncached([]string{"main"})
	scan.Images["main"] = registry.Metadata{Digest: "a", Created: time.Unix(1, 0)}
	m.Update(listed{visit: m.visit, tags: []string{"main"}, scan: scan})
	m.Update(resolved{visit: m.visit, tag: "main", err: context.DeadlineExceeded})
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "unverified")
	assert.Contains(t, text, "1970-01-01 00:00")
	assert.NotContains(t, text, "★")
	assert.Equal(t, "a", m.tagScan.Images["main"].Digest)
}

func TestMovedAliasCannotStarTheOldReleaseWhileOtherChecksRun(t *testing.T) {
	m := dashboardModel(t)
	s := m.status[m.selected]
	s.ReleaseServices = []string{"web"}
	s.Running, s.Digest = "latest", "old"
	m.status[s.ID] = s
	openPicker(t, m)
	tags := []string{"v2", "v1", "latest", "a", "b", "c"}
	scan := registry.Uncached(tags)
	scan.Images["v2"] = registry.Metadata{Digest: "new", Created: time.Unix(2, 0)}
	scan.Images["v1"] = registry.Metadata{Digest: "old", Created: time.Unix(1, 0)}
	scan.Images["latest"] = scan.Images["v1"]
	scan.Images["a"] = registry.Metadata{Digest: "a"}
	m.Update(listed{visit: m.visit, tags: tags, scan: scan})
	for _, tag := range []string{"v2", "v1", "a"} {
		m.Update(resolved{visit: m.visit, tag: tag, image: scan.Images[tag]})
	}
	m.Update(resolved{visit: m.visit, tag: "latest", image: scan.Images["v2"]})
	require.NotEmpty(t, m.loading)
	text := ansi.Strip(m.View().Content)
	assert.NotContains(t, text, "★")
	assert.Regexp(t, `v2 +latest`, text)
}

type throttledRegistry struct {
	registry.Client
	limits registry.LookupLimits
}

func (r *throttledRegistry) Limits(string) registry.LookupLimits { return r.limits }

func TestRateLimitResumesPendingTagsWithReducedConcurrency(t *testing.T) {
	m := dashboardModel(t)
	client := &throttledRegistry{limits: registry.LookupLimits{Parallel: 6}}
	m.engine.Registry = client
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"v3", "v2", "v1", "a", "b", "c", "other", "last"}})
	require.Len(t, m.loading, 6)
	press(m, "j")
	until := time.Now().Add(time.Minute)
	client.limits = registry.LookupLimits{Parallel: 3, RetryAt: until}
	_, cmd := m.Update(resolved{visit: m.visit, tag: "v3", err: registry.ErrRateLimit})
	assert.Nil(t, cmd)
	for tag := range m.loading {
		m.Update(resolved{visit: m.visit, tag: tag})
	}
	assert.Empty(t, m.loading)
	assert.NotContains(t, m.loading, "other")
	assert.NotContains(t, m.tagScan.Images, "v3")
	assert.Contains(t, ansi.Strip(m.View().Content), "rate limit")
	assert.Len(t, m.releaseRows, 8)
	assert.Nil(t, press(m, "r"))
	m.Update(tick(until.Add(-time.Second)))
	assert.Empty(t, m.loading)
	client.limits.RetryAt = time.Time{}
	m.Update(tick(until))
	assert.Equal(t, map[string]bool{"v3": true, "other": true, "last": true}, m.loading)
	assert.Equal(t, "v2", m.tag)
	assert.NotContains(t, ansi.Strip(m.View().Content), "rate limit")
}

func TestRateLimitedListRetriesOnlyOnTheSamePage(t *testing.T) {
	m := dashboardModel(t)
	until := time.Now().Add(time.Minute)
	m.engine.Registry = &throttledRegistry{limits: registry.LookupLimits{Parallel: 3, RetryAt: until}}
	openPicker(t, m)
	m.Update(listed{visit: m.visit, err: registry.ErrRateLimit})
	assert.Contains(t, ansi.Strip(m.View().Content), "retry in")
	m.Update(tick(until))
	assert.True(t, m.tagBusy)
	assert.Empty(t, m.tagError)
	assert.False(t, m.forceScan, "an automatic retry should not force a full scan")
	m.Update(listed{visit: m.visit, err: registry.ErrRateLimit})
	press(m, "q")
	m.Update(tick(until))
	assert.Equal(t, overview, m.screen)
	assert.False(t, m.tagBusy)
}

func TestPermissionFailureStopsMetadataUntilManualRefresh(t *testing.T) {
	m := dashboardModel(t)
	openPicker(t, m)
	m.Update(listed{visit: m.visit, tags: []string{"v1", "v2"}})
	m.Update(resolved{visit: m.visit, tag: "v1", err: registry.ErrAccess})
	m.Update(tick(time.Now().Add(time.Minute)))
	assert.Equal(t, registry.ErrAccess.Error(), m.lookupError)
	assert.False(t, m.tagBusy)
	press(m, "r")
	assert.True(t, m.tagBusy)
	assert.Empty(t, m.lookupError)
}

func TestExactAliasSearchAndNarrowColumns(t *testing.T) {
	m := dashboardModel(t)
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 20})
	openPicker(t, m)
	tags := []string{"v1.0.0", "latest", "main", "stable", "main-preview"}
	m.Update(listed{visit: m.visit, tags: tags})
	for _, tag := range tags {
		image := registry.Metadata{Digest: "shared", Created: time.Unix(1, 0)}
		if tag == "main-preview" {
			image = registry.Metadata{Digest: "newer", Created: time.Unix(2, 0)}
		}
		m.Update(resolved{visit: m.visit, tag: tag, image: image})
	}
	press(m, "/")
	for _, c := range "main" {
		press(m, string(c))
	}
	press(m, "enter")
	require.Len(t, m.releaseRows, 2)
	assert.Equal(t, "main-preview", m.releaseRows[0].Tags[0])
	assert.Equal(t, "main", m.tag)
	text := ansi.Strip(m.View().Content)
	assert.Regexp(t, `›   v1\.0\.0 +main`, text)
	assert.Contains(t, text, "Enter previews main")
	assert.Contains(t, text, "CREATED (UTC)")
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
