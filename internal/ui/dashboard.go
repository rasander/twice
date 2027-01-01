package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/deployment"
)

type dashboardLayout struct {
	width, column                                          int
	showReady, showMemory, showCPU, showUptime, showDeploy bool
}

// Private

func (m *Model) dashboardView(w int) []string {
	ids := m.ids()
	now := time.Now()
	rows, summary, room := m.dashboardSpace(w, now)
	title := bright.Render("Deployments")
	if m.filter != "" {
		title += "  / " + clean(m.filter)
	}
	hint := fmt.Sprintf("%d of %d", len(ids), len(m.catalog.Deployments))
	if h := m.machine; h != nil && h.ServerVersion != "" && !h.InventoryError {
		count := fmt.Sprintf("%d unmanaged", len(h.Unmanaged))
		if w >= 60 {
			hint += "  ·  " + count
		} else {
			hint = count
		}
	}
	titleRow := len(rows)
	rows = append(rows, pair(title, muted.Render(hint), w))
	if len(ids) == 0 {
		if m.filter != "" {
			return append(rows, "No matches · Esc clears the filter")
		}
		return append(rows, "No deployments yet", "Add a deployment to the catalog and press R.")
	}
	layout := newDashboardLayout(w)
	rows = append(rows, muted.Render("   "+layout.header()))
	start := m.dashboardStart(ids, room)
	for _, id := range ids[start:] {
		if room == 0 {
			break
		}
		s := m.status[id]
		children := components(s)
		rows = append(rows, m.deploymentRow(layout, s, children, now))
		room--
		if !m.openDeployments[id] {
			continue
		}
		from := 0
		if id == m.selected && len(children) > room {
			from = min(m.childOffset, len(children)-room)
			rows[titleRow] = pair(title, muted.Render(fmt.Sprintf("←→ %d–%d of %d", from+1, from+room, len(children))), w)
		}
		for idx := from; idx < len(children) && room > 0; idx++ {
			i := children[idx]
			cpu, mem := m.usageFor([]compose.Instance{i})
			rows = append(rows, layout.childRow(s, i, cpu, mem, now, idx == len(children)-1))
			room--
		}
	}
	return append(rows, summary...)
}

// Reserve the selected deployment and its children before fitting
// complete groups above it. Always start at a parent row.
func (m *Model) dashboardStart(ids []string, room int) int {
	start := max(0, slices.Index(ids, m.selected))
	for i := start; i >= 0 && room > 0; i-- {
		room--
		if m.openDeployments[ids[i]] {
			room -= len(components(m.status[ids[i]]))
		}
		if room >= 0 {
			start = i
		}
	}
	return start
}

func (m *Model) dashboardSpace(w int, now time.Time) ([]string, []string, int) {
	header := m.hostRows(w)
	if m.height >= 20 {
		header = append(header, "")
	}
	room := m.height - 7 - len(header) // Frame, deployment title and column headings.
	var summary []string
	if m.showSummary && m.height >= 19 && m.selected != "" {
		summary = m.dashboardSummary(w, now)
		if room-len(summary) < 3 {
			summary = nil
		}
	}
	return header, summary, room - len(summary)
}

func (m *Model) scrollChildren(forward bool) {
	if !m.openDeployments[m.selected] {
		return
	}
	_, _, room := m.dashboardSpace(m.width-4, time.Now())
	m.childOffset = pageOffset(m.childOffset, max(1, room-1), len(components(m.status[m.selected])), forward)
}

func (m *Model) dashboardSummary(w int, now time.Time) []string {
	s := m.status[m.selected]
	rows := []string{"", pair(paletteFor(s.ID).accent.Render(clean(m.title())), muted.Render("i inspect · g logs · l deployment log"), w)}
	switch {
	case s.Issue != "":
		rows = append(rows, warn.Render(clean(s.Issue)), muted.Render(clean(s.Path)))
	case s.Absent():
		rows = append(rows, "Press Enter to inspect components and actions", muted.Render(s.Model.Repository))
	case !m.openDeployments[s.ID]:
		var summary []string
		for _, i := range s.Instances {
			summary = append(summary, i.Label()+" "+i.Status)
		}
		if len(summary) == 0 {
			summary = s.ReleaseServices
		}
		rows = append(rows, clip(clean(strings.Join(summary, "   ")), w))
	}
	cpu, mem := m.usageFor(s.Instances)
	rows = append(rows, muted.Render("CPU ")+bright.Render(cpu)+muted.Render("  MEM ")+bright.Render(mem)+muted.Render("  Uptime ")+bright.Render(uptime(s.RunningSince(), now)),
		muted.Render("Last deploy (UTC) ")+bright.Render(lastDeploy(s)))
	if alerts := m.warnings(s); len(alerts) > 0 {
		rows = append(rows, warn.Render(clean(alerts[0])))
	} else if m.metricError != "" {
		rows = append(rows, warn.Render(clean(m.metricError)))
	}
	return rows
}

func (l dashboardLayout) header() string {
	app, env := "APPLICATION", "ENVIRONMENT"
	if l.column < 12 {
		app, env = "APP", "ENV"
	}
	return l.identity(app, env, "RUNNING", "READY", "HEALTH") +
		l.metrics("CPU", "MEM", "LAST DEPLOY (UTC)", "UPTIME")
}

func (l dashboardLayout) identity(app, env, running, ready, health string) string {
	col := func(v string) string { return pad(v, l.column-1) + " " }
	line := col(app) + col(env) + col(running)
	if l.showReady {
		line += pad(ready, 7)
	}
	return line + pad(health, 13)
}

func (l dashboardLayout) metrics(cpu, mem, deployed, up string) string {
	var line string
	if l.showCPU {
		line += fmt.Sprintf("  %7s", cpu)
	}
	if l.showMemory {
		line += fmt.Sprintf("  %9s", mem)
	}
	if l.showDeploy {
		line += "  " + pad(deployed, 17)
	}
	if l.showUptime {
		line += "  " + up
	}
	return line
}

func (m *Model) deploymentRow(l dashboardLayout, s deployment.Status, items []compose.Instance, now time.Time) string {
	app, env, _ := strings.Cut(s.ID, "/")
	theme := paletteFor(s.ID)
	if theme.production {
		env = strings.ToUpper(env)
		if l.column <= len(env) {
			env = "PROD"
		}
		env = theme.badge.Render(env)
	}
	health := dot(s.Health)
	switch {
	case s.StateIssue != "":
		health = warn.Render("◆ state file")
	case s.Pending:
		health = warn.Render("◆ pending")
	case s.Drift:
		health = warn.Render("◆ drift")
	}
	cpu, mem := m.usageFor(s.Instances)
	line := l.identity(app, env, clean(s.Running), readiness(s, items), health)
	line += l.metrics(cpu, mem, lastDeploy(s), uptime(s.RunningSince(), now))
	fold := "▸ "
	if m.openDeployments[s.ID] {
		fold = "▾ "
	}
	if s.ID == m.selected {
		return theme.focus.Render(pad("›"+fold+clean(ansi.Strip(line)), l.width))
	}
	return muted.Render(" "+fold) + clip(line, l.width-3)
}

func (l dashboardLayout) childRow(s deployment.Status, i compose.Instance, cpu, mem string, now time.Time, last bool) string {
	branch := "├─ "
	if last {
		branch = "└─ "
	}
	imageWidth := l.column
	if l.showReady {
		imageWidth += 7
	}
	label, status := componentLabel(s, i)
	deployed, up := componentTimes(i, now)
	line := muted.Render("   "+branch) + pad(label, 2*l.column-4) + " "
	line += muted.Render(pad(clean(componentImage(s, i)), imageWidth-1)) + " "
	return line + pad(dot(status), 13) + l.metrics(cpu, mem, deployed, up)
}

// Helpers

// The last page can overlap its predecessor. Step back to the previous
// page boundary so reversing direction restores the same rows.
func pageOffset(offset, size, total int, forward bool) int {
	last := max(0, total-size)
	offset = min(offset, last)
	if forward {
		return min(last, (offset/size+1)*size)
	}
	return max(0, offset-1) / size * size
}

func newDashboardLayout(w int) dashboardLayout {
	l := dashboardLayout{width: w}
	space := w - 3 - 13 // Cursor, indent and health.
	// Reserve the identity columns, then add optional columns in priority order.
	for _, column := range []struct {
		size int
		show *bool
	}{
		{7, &l.showReady},
		{11, &l.showMemory},
		{9, &l.showCPU},
		{9, &l.showUptime},
		{19, &l.showDeploy},
	} {
		if space-column.size < 3*11 {
			break
		}
		*column.show = true
		space -= column.size
	}
	l.column = space / 3
	return l
}

func lastDeploy(s deployment.Status) string {
	if s.Saved == nil {
		return "—"
	}
	return timestamp(s.Saved.VerifiedAt)
}

func timestamp(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("2006-01-02 15:04")
}

func uptime(since, now time.Time) string {
	elapsed := now.Sub(since)
	if since.IsZero() || elapsed < 0 {
		return "—"
	}
	seconds := int(elapsed / time.Second)
	minutes, hours, days := seconds/60, seconds/3600, seconds/86400
	switch {
	case days >= 100:
		return fmt.Sprintf("%dd", days)
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours%24)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes%60)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds%60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}
