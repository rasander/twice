//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/ui"
)

// Helpers

// Exercise the real model and commands without taking over the test runner's TTY.
func promoteFromDashboard(t *testing.T, path, digest string, created time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	m := ui.New(ctx, path)
	events := make(chan tea.Msg, 32)
	run := func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		go func() {
			msg := cmd()
			select {
			case events <- msg:
			case <-ctx.Done():
			}
		}()
	}
	send := func(msg tea.Msg) {
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, cmd := range batch {
				run(cmd)
			}
			return
		}
		_, cmd := m.Update(msg)
		run(cmd)
	}
	waitFor := func(text string) {
		t.Helper()
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		for !strings.Contains(ansi.Strip(m.View().Content), text) {
			select {
			case msg := <-events:
				send(msg)
			case <-timer.C:
				t.Fatalf("waiting for %q in\n%s", text, ansi.Strip(m.View().Content))
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	key := func(code rune) { send(tea.KeyPressMsg{Code: code}) }
	run(m.Init())
	send(tea.WindowSizeMsg{Width: 110, Height: 32})
	waitFor("v1.9.0")
	waitFor("v1.10.0")
	key(tea.KeyEnter)
	waitFor("Components")
	waitFor("web #1")
	waitFor("worker #1")
	waitFor("helper #1")
	waitFor("Actions")
	require.NotContains(t, ansi.Strip(m.View().Content), "Loading registry tags")
	key(tea.KeyEnter)
	waitFor("3 tags")
	waitFor("★ v1.9.0")
	waitFor(created.UTC().Format("2006-01-02 15:04"))
	require.NotContains(t, ansi.Strip(m.View().Content), "★ v1.10.0")
	key(tea.KeyEscape)
	waitFor("Components")
	key(tea.KeyTab)
	key(tea.KeyEnter)
	waitFor("Console · web #1")
	key('g')
	waitFor("web-started")
	key(tea.KeyEscape)
	key('a')
	key('p')
	waitFor("[ Cancel ]")
	require.Contains(t, ansi.Strip(m.View().Content), digest)
	key('l')
	waitFor("Preview commands")
	waitFor("exit 0")
	key('q')
	waitFor("[ Cancel ]")
	key(tea.KeyEnter)
	waitFor("Cancelled")
	key('a')
	key('p')
	waitFor("[ Cancel ]")
	key(tea.KeyPgDown)
	waitFor("Services may be briefly unavailable.")
	key(tea.KeyTab)
	key(tea.KeyEnter)
	waitFor("Deployment log")
	waitFor("Verified · Deploy version running in staging complete")
	waitFor("exit 0")
	key('q')
	waitFor("Components")
	key('l')
	waitFor("1/2")
	waitFor("exit 0")
	key(tea.KeyLeft)
	waitFor("2/2")
	key('q')
	waitFor("Components")
}
