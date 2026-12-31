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
	"github.com/rasander/twice/internal/state"
)

func TestDeploymentListSamplesAllProjectsTogether(t *testing.T) {
	m := dashboardModel(t)
	prod := m.status["shop/production"]
	prod.Instances = []compose.Instance{
		{ID: "prod-web", Service: "web", Status: "running"},
		{ID: "prod-worker", Service: "worker", Status: "running"},
		{ID: "prod-redis", Service: "redis", Status: "running"},
	}
	m.status[prod.ID] = prod
	stage := m.status["shop/staging"]
	stage.Instances = []compose.Instance{
		{ID: "stage-web", Service: "web", Status: "running"},
		{ID: "stage-worker", Service: "worker", Status: "exited"},
	}
	m.status[stage.ID] = stage
	m.engine.Docker = compose.Client{Host: "unix:///test", Run: func(_ context.Context, call compose.Invocation) ([]byte, error) {
		assert.Equal(t, []string{"--host", "unix:///test", "stats", "--no-stream", "--no-trunc", "--format", "json", "prod-web", "prod-worker", "prod-redis", "stage-web"}, call.Args)
		return []byte(`[
			{"ID":"stage-web","CPUPerc":"7%","MemUsage":"2GiB / 4GiB"},
			{"ID":"prod-worker","CPUPerc":"2%","MemUsage":"10MiB / 4GiB"},
			{"ID":"prod-redis","CPUPerc":"0.5%","MemUsage":"1024KiB / 4GiB"},
			{"ID":"prod-web","CPUPerc":"1%","MemUsage":"1MiB / 4GiB"}
		]`), nil
	}}
	press(m, "d")
	require.False(t, m.expanded)
	cmd := m.measure()
	require.NotNil(t, cmd)
	press(m, "j")
	m.Update(cmd())
	require.False(t, m.fetching)

	for _, w := range []int{80, 108, 132} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		text := ansi.Strip(m.View().Content)
		assert.Regexp(t, `(?s)PROD.*3\.5% +[^\n]*12\.0 MiB.*staging.*7\.0% +[^\n]*2\.0 GiB`, text)
	}
	m.Update(measured{visit: m.visit - 1, err: context.Canceled})
	press(m, "k")
	assert.Contains(t, ansi.Strip(m.View().Content), "3.5%")
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
	assert.NotContains(t, ansi.Strip(m.View().Content), "3.5%")
	press(m, "d")
	summary := ansi.Strip(m.View().Content)
	assert.Contains(t, summary, "CPU 3.5%  MEM 12.0 MiB  Uptime")
	assert.Contains(t, summary, "Last deploy (UTC)")
	assert.NotContains(t, summary, "2.0 GiB")
}

func TestDashboardRowTimingAndWidth(t *testing.T) {
	m := dashboardModel(t)
	now := time.Date(2026, 12, 31, 9, 10, 0, 0, time.UTC)
	s := m.status[m.selected]
	s.Saved = &state.Release{VerifiedAt: time.Date(2026, 9, 1, 13, 35, 0, 0, time.FixedZone("local", 7200))}
	s.ReleaseServices = []string{"web"}
	s.Instances[0].StartedAt = now.Add(-26 * time.Hour)
	for width := 48; width <= 132; width++ {
		layout := newDashboardLayout(width - 4)
		header := layout.header()
		row := ansi.Strip(layout.row(s, "100.0%", "999.9 MiB", now, false))
		assert.LessOrEqual(t, ansi.StringWidth(row), width-4)
		for _, field := range []struct {
			heading, value string
			minWidth       int
		}{
			{"LAST DEPLOY (UTC)", "2026-09-01 11:35", 108},
			{"UPTIME", "1d 2h", 89},
			{"CPU", "100.0%", 80},
			{"MEM", "999.9 MiB", 71},
		} {
			visible := width >= field.minWidth
			assert.Equal(t, visible, strings.Contains(header, field.heading), "header at %d columns: %s", width, header)
			assert.Equal(t, visible, strings.Contains(row, field.value), "row at %d columns: %s", width, row)
		}
	}
	s.Instances[0].Status = "exited"
	s.Saved = nil
	assert.Equal(t, "—", lastDeploy(s))
	assert.Equal(t, "—", uptime(s.RunningSince(), now))
	assert.Equal(t, "—", uptime(now.Add(time.Second), now))
}

func TestDashboardDoesNotShowPartialTotals(t *testing.T) {
	m := dashboardModel(t)
	instances := []compose.Instance{{ID: "web", Status: "running"}, {ID: "worker", Status: "running"}}
	m.metrics = map[string]compose.Stat{"web": {CPUPerc: "0%", MemUsage: "3MiB / 1GiB"}}
	cpu, mem := m.usageFor(instances)
	assert.Equal(t, "—", cpu)
	assert.Equal(t, "—", mem)
	m.metrics["worker"] = compose.Stat{CPUPerc: "--", MemUsage: "1MiB / 1GiB"}
	cpu, mem = m.usageFor(instances)
	assert.Equal(t, "—", cpu)
	assert.Equal(t, "4.0 MiB", mem)
}
