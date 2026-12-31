package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rasander/twice/internal/deployment"
)

type dashboardLayout struct {
	width, column                                          int
	showReady, showMemory, showCPU, showUptime, showDeploy bool
}

// Private

func (m *Model) dashboardView(w int) []string {
	ids := m.ids()
	title := bright.Render("Deployments")
	if m.filter != "" {
		title += "  / " + clean(m.filter)
	}
	rows := []string{pair(title, muted.Render(fmt.Sprintf("%d of %d", len(ids), len(m.catalog.Deployments))), w), ""}
	if len(ids) == 0 {
		if m.filter != "" {
			return append(rows, "No matches · Esc clears the filter")
		}
		return append(rows, "No deployments yet", "Add a deployment to the catalog and press R.")
	}
	layout := newDashboardLayout(w)
	rows = append(rows, muted.Render("   "+layout.header()))
	now := time.Now()
	var summary []string
	if m.expanded && m.height >= 19 {
		summary = m.dashboardSummary(w, now)
	}
	from, to := window(len(ids), slices.Index(ids, m.selected), m.height-8-len(summary))
	for _, id := range ids[from:to] {
		s := m.status[id]
		cpu, mem := m.usageFor(s.Instances)
		rows = append(rows, layout.row(s, cpu, mem, now, id == m.selected))
	}
	return append(rows, summary...)
}

func (m *Model) dashboardSummary(w int, now time.Time) []string {
	s := m.status[m.selected]
	rows := []string{"", pair(paletteFor(s.ID).accent.Render(clean(m.title())), muted.Render("i inspect · g logs · l deployment log"), w)}
	switch {
	case s.Issue != "":
		rows = append(rows, warn.Render(clean(s.Issue)), muted.Render(clean(s.Path)))
	case s.Absent():
		rows = append(rows, "Press Enter to inspect components and actions", muted.Render(s.Model.Repository))
	default:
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

func (l dashboardLayout) row(s deployment.Status, cpu, mem string, now time.Time, active bool) string {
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
	line := l.identity(app, env, clean(s.Running), readiness(s, components(s)), health)
	line += l.metrics(cpu, mem, lastDeploy(s), uptime(s.RunningSince(), now))
	return theme.selected(line, active, l.width)
}

// Helpers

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
