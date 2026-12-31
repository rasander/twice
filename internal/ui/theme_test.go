package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/deployment"
)

func TestProductionUsesTheEnvironmentSegment(t *testing.T) {
	for _, id := range []string{"shop/production", "shop/Prod", "shop/PRODUCTION"} {
		assert.True(t, paletteFor(id).production, id)
	}
	for _, id := range []string{"", "production/staging", "shop/preproduction", "shop/prod-preview"} {
		assert.False(t, paletteFor(id).production, id)
	}
}

func TestEnvironmentColorsAtTerminalDepths(t *testing.T) {
	for _, profile := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ANSI256, colorprofile.ANSI} {
		render := func(s string) string {
			var b strings.Builder
			writer := colorprofile.Writer{Forward: &b, Profile: profile}
			_, err := writer.WriteString(s)
			require.NoError(t, err)
			return b.String()
		}
		prod, stage := paletteFor("shop/production"), paletteFor("shop/staging")
		assert.NotEqual(t, render(prod.badge.Render("twice")), render(stage.badge.Render("twice")), profile.String())
		assert.NotEqual(t, render(prod.selected("Release", true, 30)), render(stage.selected("Release", true, 30)), profile.String())
	}
}

func TestEnvironmentFollowsSelectionAndSurvivesNavigation(t *testing.T) {
	m := dashboardModel(t)
	m.host = strings.Repeat("long-host", 12)
	m.engine.Docker.Host = "unix:///" + strings.Repeat("some-dir/", 12) + "docker.sock"
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 14})
	header := func() string {
		top, _, _ := strings.Cut(m.View().Content, "\n")
		assert.LessOrEqual(t, ansi.StringWidth(top), 48)
		return top
	}
	assert.Contains(t, header(), productionPalette.badge.Render(" PRODUCTION "))
	press(m, "j")
	assert.Contains(t, header(), standardPalette.badge.Render(" STAGING "))
	assert.NotContains(t, header(), "PRODUCTION")
	assert.Contains(t, m.View().Content, productionPalette.badge.Render("PROD"))
	press(m, "k")

	for _, page := range []screen{overview, actions, componentActions, console, restart, releases, logs, stats, info, helpScreen, preview, confirm, previewLog, applying, operationResult, history} {
		m.enter(page)
		assert.Contains(t, ansi.Strip(header()), "PRODUCTION")
		assert.Contains(t, ansi.Strip(m.View().Content), strings.Repeat("═", 44))
	}
}

func TestPromotionHighlightsProductionAndKeepsCancelFocused(t *testing.T) {
	m := dashboardModel(t)
	source := m.status["shop/staging"]
	m.enter(preview)
	m.Update(planned{visit: m.visit, plan: deployment.Plan{
		Target: m.status[m.selected], Source: &source, Request: deployment.Request{Action: deployment.Promote},
	}})
	require.Equal(t, confirm, m.screen)
	text := ansi.Strip(m.View().Content)
	assert.Contains(t, text, "shop/staging")
	assert.Contains(t, text, "▶ [ Cancel ]")
	assert.Contains(t, text, "Confirm PRODUCTION")
	press(m, "tab")
	assert.Contains(t, m.View().Content, productionPalette.badge.Render("▶ [ Confirm PRODUCTION ]"))
	assert.NotContains(t, standardPalette.confirmation(true), "PRODUCTION")
}
