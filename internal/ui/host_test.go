package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deployment"
)

func TestDashboardHostHealth(t *testing.T) {
	m := dashboardModel(t)
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "Checking Docker")
	h := sampleHost(2)
	m.Update(hostRead{gen: m.gen, host: h})
	assert.Contains(t, text(), "Docker online")
	assert.Contains(t, text(), "3 managed / 5 total")
	assert.Contains(t, text(), "2 running")
	assert.Contains(t, text(), "2 unmanaged")
	assert.Contains(t, text(), "50% free")
	assert.Contains(t, text(), "4 CPUs")
	assert.Contains(t, text(), "8.0 GiB RAM")
	press(m, "/")
	press(m, "x")
	press(m, "enter")
	assert.Contains(t, text(), "3 managed / 5 total")
	assert.Contains(t, text(), "No matches")
	h.Unhealthy, h.Restarting = 1, 2
	h.Disk.Available = 9 << 30
	m.Update(hostRead{gen: m.gen, host: h})
	assert.Contains(t, text(), "1 unhealthy")
	assert.Contains(t, text(), "2 restarting")
	assert.Contains(t, text(), "CRITICAL")
	m.Update(hostRead{gen: m.gen - 1, host: sampleHost(99)})
	assert.Contains(t, text(), "3 managed / 5 total")
	h.InventoryError = true
	m.Update(hostRead{gen: m.gen, host: h})
	assert.Contains(t, text(), "Inventory unavailable")
	assert.NotContains(t, text(), "managed /")
	m.Update(hostRead{gen: m.gen, host: deployment.Host{}})
	assert.Contains(t, text(), "Docker unavailable")
	assert.Contains(t, text(), "Disk unavailable")
	assert.NotContains(t, text(), "0 managed")
}

func TestHostChecksRunOncePerScanAndRecover(t *testing.T) {
	m := dashboardModel(t)
	m.catalog = config.Catalog{}
	m.readingHost = false
	offline := true
	m.engine.Docker = compose.Client{Host: "unix:///test", Run: func(ctx context.Context, call compose.Invocation) ([]byte, error) {
		if offline {
			return nil, context.DeadlineExceeded
		}
		if call.Args[2] == "info" {
			return []byte(`{"ServerVersion":"29.1","NCPU":2,"MemTotal":1073741824}`), nil
		}
		return []byte("[]"), nil
	}}
	cmd := m.scan()
	require.NotNil(t, cmd)
	assert.Nil(t, m.scan())
	m.Update(cmd())
	assert.Contains(t, ansi.Strip(m.View().Content), "Docker unavailable")
	offline = false
	cmd = press(m, "r")
	require.NotNil(t, cmd)
	m.Update(cmd())
	assert.Contains(t, ansi.Strip(m.View().Content), "0 managed / 0 total")
}

func TestUnmanagedRefreshOnlyReadsHostInventory(t *testing.T) {
	m := dashboardModel(t)
	m.Update(hostRead{gen: m.gen, host: sampleHost(2)})
	m.engine.Docker = compose.Client{Host: "unix:///test", Run: func(_ context.Context, call compose.Invocation) ([]byte, error) {
		switch call.Args[2] {
		case "info":
			return []byte(`{"ServerVersion":"29.1"}`), nil
		case "container":
			return []byte("[]"), nil
		}
		t.Fatalf("unexpected Docker command %v", call.Args)
		return nil, nil
	}}
	press(m, "u")
	cmd := press(m, "r")
	require.NotNil(t, cmd)
	assert.Empty(t, m.reading, "refreshing the inventory should skip Compose projects")
	m.Update(cmd())
	assert.Contains(t, ansi.Strip(m.View().Content), "No unmanaged containers")
	press(m, "q")
	require.NotNil(t, m.scan())
	assert.True(t, m.reading[m.selected], "returning to the dashboard must resume inspections")
}

func TestDiskThresholds(t *testing.T) {
	for _, tt := range []struct {
		free   uint64
		status string
	}{
		{0, "CRITICAL"}, {10, "CRITICAL"}, {11, "LOW"}, {20, "LOW"}, {21, ""},
	} {
		text := ansi.Strip(diskStatus(compose.Disk{Path: "/var/lib/docker", Total: 100 << 30, Available: tt.free << 30}))
		assert.Contains(t, text, "Docker disk")
		if tt.status == "" {
			assert.NotContains(t, text, "LOW")
			assert.NotContains(t, text, "CRITICAL")
		} else {
			assert.Contains(t, text, tt.status)
		}
	}
}

func TestUnmanagedContainersAreReadOnly(t *testing.T) {
	m := dashboardModel(t)
	m.Update(hostRead{gen: m.gen, host: sampleHost(40)})
	press(m, "j")
	press(m, " ")
	selected := m.selected
	press(m, "u")
	require.Equal(t, unmanaged, m.screen)
	text := func() string { return ansi.Strip(m.View().Content) }
	assert.Contains(t, text(), "READ ONLY")
	assert.Contains(t, text(), "external-00")
	assert.NotContains(t, text(), "STAGING")
	assert.NotContains(t, text(), "managed-app")
	for _, k := range []string{"enter", "a", "i", "s", "c", "g", "l", "d", " ", "+", "-", "p", "v", "/", "tab"} {
		assert.Nil(t, press(m, k), k)
		assert.Equal(t, unmanaged, m.screen, k)
		assert.Equal(t, selected, m.selected)
	}
	press(m, "j")
	assert.NotContains(t, text(), "external-00")
	assert.Contains(t, text(), "external-01")
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	assert.Greater(t, m.unmanagedOffset, 1)
	previous := text()
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	assert.Equal(t, previous, text())
	m.Update(hostRead{gen: m.gen, host: sampleHost(1)})
	assert.Zero(t, m.unmanagedOffset)
	assert.Contains(t, text(), "external-00")
	m.Update(hostRead{gen: m.gen, host: sampleHost(0)})
	assert.Contains(t, text(), "No unmanaged containers")
	press(m, "q")
	assert.Equal(t, dashboard, m.screen)
	assert.Equal(t, selected, m.selected)
	assert.True(t, m.openDeployments[selected])
}

func TestUnmanagedViewWithEmptyCatalog(t *testing.T) {
	m := dashboardModel(t)
	m.catalog = config.Catalog{}
	m.selectID("")
	m.Update(hostRead{gen: m.gen, host: sampleHost(1)})
	press(m, "u")
	assert.Contains(t, ansi.Strip(m.View().Content), "external-00")
	press(m, "esc")
	assert.Equal(t, dashboard, m.screen)
}

func TestExpandedDashboardAndInventoryFitTerminal(t *testing.T) {
	m := overviewModel(t)
	h := sampleHost(45)
	h.Disk.Available = 2 << 30
	h.Unhealthy, h.Restarting, h.Paused = 2, 1, 1
	m.Update(hostRead{gen: m.gen, host: h})
	press(m, "+")
	for _, size := range []tea.WindowSizeMsg{{Width: 48, Height: 14}, {Width: 70, Height: 19}, {Width: 80, Height: 24}, {Width: 132, Height: 28}} {
		m.Update(size)
		for _, page := range []screen{dashboard, unmanaged} {
			require.Equal(t, page, m.screen)
			content := ansi.Strip(m.View().Content)
			lines := strings.Split(content, "\n")
			assert.Len(t, lines, size.Height)
			for _, line := range lines {
				assert.LessOrEqual(t, ansi.StringWidth(line), size.Width)
			}
			assert.Contains(t, content, "CRITICAL")
			assert.Contains(t, content, "3 managed / 48 total")
			if page == dashboard {
				assert.Contains(t, content, "›▾ shop")
				assert.Contains(t, content, "├─ web #1")
			} else {
				assert.Contains(t, content, "READ ONLY")
			}
			press(m, "u")
		}
	}
}

// Helpers

func sampleHost(unmanagedCount int) deployment.Host {
	h := deployment.Host{
		ServerVersion: "29.1.0", Images: 12, NCPU: 4, MemTotal: 8 << 30,
		Disk:       compose.Disk{Path: "/", Total: 100 << 30, Available: 50 << 30},
		Containers: []compose.Container{{Name: "managed-app"}, {}, {}},
		Running:    2, Stopped: 1 + unmanagedCount,
	}
	for n := range unmanagedCount {
		c := compose.Container{ID: fmt.Sprintf("%012x", n), Name: fmt.Sprintf("external-%02d", n), Image: "busybox", State: "exited", Status: "Exited (0) 3 days ago"}
		h.Containers = append(h.Containers, c)
		h.Unmanaged = append(h.Unmanaged, c)
	}
	return h
}
