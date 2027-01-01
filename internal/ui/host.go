package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/rasander/twice/internal/compose"
)

// Private

func (m *Model) hostRows(w int) []string {
	h := m.machine
	if h == nil {
		return []string{muted.Render("○ Checking Docker and disk space…")}
	}
	disk := diskStatus(h.Disk)
	if h.ServerVersion == "" {
		return []string{danger.Render("× Docker unavailable") + muted.Render("  Check daemon and socket access"), disk}
	}

	status := good.Render("● Docker online")
	counts := warn.Render("Inventory unavailable")
	var activity, issues []string
	if !h.InventoryError {
		total := len(h.Containers)
		counts = fmt.Sprintf("%d managed / %d total", total-len(h.Unmanaged), total)
		if w >= 56 {
			counts += " containers"
		}
		activity = append(activity, fmt.Sprintf("%d running", h.Running))
		if h.Stopped > 0 {
			activity = append(activity, fmt.Sprintf("%d stopped", h.Stopped))
		}
		if h.Unhealthy > 0 {
			issues = append(issues, danger.Render(fmt.Sprintf("%d unhealthy", h.Unhealthy)))
		}
		if h.Restarting > 0 {
			issues = append(issues, warn.Render(fmt.Sprintf("%d restarting", h.Restarting)))
		}
		if h.Paused > 0 {
			issues = append(issues, warn.Render(fmt.Sprintf("%d paused", h.Paused)))
		}
	}
	activity = append(activity, "v"+clean(h.ServerVersion))
	capacity := []string{fmt.Sprintf("%d CPUs", h.NCPU), sizeText(h.MemTotal) + " RAM", fmt.Sprintf("%d images", h.Images)}
	problems := strings.Join(issues, " · ")
	first := hostLine(status, bright.Render(counts), w, activity...)
	if problems != "" && ansi.StringWidth(disk)+ansi.StringWidth(problems)+2 > w {
		return []string{first, hostLine(disk, "", w, capacity...), problems}
	}
	return []string{first, hostLine(disk, problems, w, capacity...)}
}

func (m *Model) unmanagedSpace() ([]string, int) {
	rows := m.hostRows(m.width - 4)
	// Reserve the title, column headings and standard frame.
	return rows, max(1, m.height-7-len(rows))
}

func (m *Model) scrollUnmanaged(delta int, page bool) {
	if m.screen != unmanaged || m.machine == nil {
		return
	}
	_, size := m.unmanagedSpace()
	total := len(m.machine.Unmanaged)
	if page {
		m.unmanagedOffset = pageOffset(m.unmanagedOffset, size, total, delta > 0)
	} else {
		m.unmanagedOffset = max(0, min(m.unmanagedOffset+delta, total-size))
	}
}

func (m *Model) unmanagedView(w int) ([]string, string) {
	rows, size := m.unmanagedSpace()
	rows = append(rows, pair(bright.Render("Unmanaged containers"), warn.Render("READ ONLY"), w))
	if m.machine == nil || m.machine.ServerVersion == "" || m.machine.InventoryError {
		return append(rows, muted.Render("Waiting for container inventory…")), ""
	}
	items := m.machine.Unmanaged
	if len(items) == 0 {
		return append(rows, muted.Render("No unmanaged containers")), ""
	}
	from := m.unmanagedOffset
	to := min(len(items), from+size)
	rows = append(rows, muted.Render(containerLine(w, "NAME", "IMAGE", "STATE", "STATUS", "PROJECT")))
	for _, c := range items[from:to] {
		state := c.State
		if c.Unhealthy() {
			state = "unhealthy"
		}
		rows = append(rows, containerLine(w, clean(c.Name), clean(c.Image), dot(clean(state)), clean(c.Status), clean(c.Project)))
	}
	return rows, fmt.Sprintf("%d–%d of %d · actions disabled", from+1, to, len(items))
}

// Helpers

// Keep the daemon and storage states visible before adding capacity data.
func hostLine(left, right string, w int, extras ...string) string {
	for _, extra := range extras {
		if ansi.StringWidth(left)+ansi.StringWidth(right)+ansi.StringWidth(extra)+5 <= w {
			left += muted.Render(" · ") + extra
		}
	}
	if right == "" {
		return left
	}
	return pad(left, w-ansi.StringWidth(right)) + right
}

func diskStatus(disk compose.Disk) string {
	if disk.Total == 0 {
		return warn.Render("Disk unavailable")
	}
	label := "Docker disk"
	if disk.Path == "/" {
		label = "Host disk /"
	}
	free := 100 * float64(disk.Available) / float64(disk.Total)
	value := fmt.Sprintf("%s  %.0f%% free (%s)", label, free, sizeText(disk.Available))
	switch {
	case free <= 10:
		return danger.Render(value + " CRITICAL")
	case free <= 20:
		return warn.Render(value + " LOW")
	default:
		return value
	}
}

func containerLine(w int, name, image, state, status, project string) string {
	extra := ""
	if w >= 108 {
		extra = "  " + pad(project, 20)
	}
	if w >= 68 {
		extra = "  " + pad(status, 21) + extra
	}
	const stateWidth = 12 // "◆ restarting"
	space := w - ansi.StringWidth(extra) - stateWidth - 4
	// Compose names often differ only at the service or replica suffix.
	if excess := ansi.StringWidth(name) - space/2; excess > 0 {
		name = ansi.TruncateLeft(name, excess+1, "…")
	}
	return pad(name, space/2) + "  " + pad(image, space-space/2) + "  " + pad(state, stateWidth) + extra
}
