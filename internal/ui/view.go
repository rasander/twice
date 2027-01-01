package ui

import (
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rasander/twice/internal/deployment"
)

const helpText = `Twice  ·  single-host Docker Compose dashboard
Inspired by ONCE, a project by 37signals.
https://github.com/basecamp/once

 ↑ ↓ or j k    Move the cursor
 Space         Expand or collapse the selected deployment
 + / -         Expand or collapse all deployments
 ← →           Page through a long list of nested services
 u             Unmanaged containers (read only)
 ★             Running image in the selected deployment
 Enter         Open a deployment or select an action
 Tab           Switch between components and actions
 Release       Browse tags and preview a deploy
 ← →           Choose a tag on a release with aliases
 /             Search this list
 a             Actions, restart and promotion
 l             Deployment log and command history
 d / i         Toggle summary / inspect services and files
 c / s / g     Console / stats / logs
               On a component, c and g target that row
 Tab / f       Change log service / pause or follow
 r / R         Refresh status or tags / reload YAML
 q / Esc       Go back one level
 q             Quit from the deployment list

Running comes from Docker. Saved is the last verified release.
Compose shows the image declared in your hand-edited files.`

var (
	bright = lipgloss.NewStyle().Bold(true)
	muted  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	good   = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	warn   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	danger = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
)

func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// Private

func (m *Model) spinner() string {
	return paletteFor(m.status[m.selected].ID).accent.Render(string([]rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[m.frame%10]))
}

func (m *Model) render() string {
	if m.width < 48 || m.height < 14 {
		hint := "q back"
		switch {
		case m.screen == applying:
			hint = "ctrl+c interrupt"
		case m.editing:
			hint = "esc clear"
		case m.screen == dashboard:
			hint = "q quit"
		}
		return clip("Twice · "+hint+" · resize to 48×14 or larger", m.width)
	}
	w := m.width - 4
	var body []string
	var help string
	s := m.status[m.selected]
	if m.screen == unmanaged {
		s = deployment.Status{}
	}
	theme := paletteFor(s.ID)
	note := m.notice
	switch {
	case !m.ready:
		body = []string{m.spinner() + " Loading catalog"}
		help = "q quit"
	case m.failure != "":
		body = []string{danger.Render("Cannot load catalog"), "", ansi.Hardwrap(clean(m.failure), w, true), "", "Edit the file, then press R to retry."}
		help = "R reload   q quit"
	default:
		switch m.screen {
		case dashboard:
			body = m.dashboardView(w)
			fold := "expand"
			if m.openDeployments[m.selected] {
				fold = "collapse"
			}
			help = "↑↓ move  Space " + fold + "  +/- all  ↵ open  u unmanaged  / filter  ?  q quit"
			if w >= 100 {
				help = "↑↓ move  Space " + fold + "  +/- all  enter open  u unmanaged  / filter  a actions  R reload  ?  q quit"
			} else if w < 75 {
				help = "Space toggle  +/- all  u other  ↵ open  ?  q"
			}
			if len(m.catalog.Deployments) == 0 {
				help = "u unmanaged   R reload YAML   q quit"
			}
		case unmanaged:
			body, note = m.unmanagedView(w)
			help = "↑↓ scroll   PgUp/PgDn page   r refresh   u/q/esc back"
			if w < 54 {
				help = "↑↓ scroll   r refresh   u/q back"
			}
		case overview:
			body = m.overviewView(w, s)
			if note == "" {
				note = m.overviewNote(s)
			}
			focusTarget := "components"
			if m.componentFocus {
				focusTarget = "actions"
			}
			help = "↑↓ move  enter select  tab " + focusTarget + "  a all actions  i info  q/esc back"
			if w < 72 {
				help = "↑↓ move  ↵ select  tab switch  a all  q back"
			}
		case releases:
			body = m.releaseView(w, s)
			if note == "" {
				note = m.releaseNote()
			}
			help = "↑↓ move  / filter  enter preview  r refresh  a actions  g logs  q/esc back"
		case actions, componentActions, console, restart:
			body = m.menuView(w)
			help = "↑↓ move   enter select   q/esc back"
		case preview, previewLog, applying, operationResult, history:
			body, help = m.operationBody(w)
		case confirm:
			title := string(m.plan.Request.Action)
			if m.plan.Request.AllServices {
				title = "Restart all services"
			}
			if m.plan.Target.Absent() {
				title = "First deploy · create services"
			}
			body = []string{bright.Render(title) + "   " + theme.accent.Render(clean(m.title())), m.view.View(), "", theme.confirmation(m.accept)}
			help = "↑↓ scroll  l commands  tab choice  enter select  q/esc cancel"
		case helpScreen, info, stats, logs:
			heading := map[screen]string{helpScreen: "HELP", info: "DETAILS", stats: "STATS", logs: "LOGS"}[m.screen]
			if m.screen == stats {
				note = m.metricError
			}
			help = "↑↓ scroll   q/esc back"
			if m.screen == logs {
				filter := m.logService
				if filter == "" {
					filter = "all services"
				}
				state := "paused"
				if m.follow {
					state = "following"
				}
				heading += "  ·  " + filter + "  ·  " + state
				help = "↑↓ scroll   tab service   f follow   q/esc back"
			}
			body = []string{pair(theme.accent.Render(clean(m.selected)), muted.Render(clean(heading)), w), "", m.view.View()}
		}
	}
	if m.editing {
		filter := m.filter
		if m.screen == releases {
			filter = m.tagFilter
		}
		note = "/ " + filter + "▌"
		help = "enter keep filter   esc clear"
	}
	if m.screen == dashboard && note == "" {
		note = clean(m.engine.Path)
	}
	top, rule := theme.header(w, s.ID, m.host, m.engine.Docker.Host)
	lines := []string{top, rule}
	for _, line := range body {
		lines = append(lines, strings.Split(line, "\n")...)
	}
	lines = lines[:min(len(lines), m.height-3)]
	for len(lines) < m.height-3 {
		lines = append(lines, "")
	}
	status := warn.Render(clean(note))
	if note == m.engine.Path {
		status = muted.Render(clean(note))
	}
	if m.width < 76 && m.screen == releases && !m.editing {
		help = "↑↓ move  ↵ open  a actions  / filter  q back"
	}
	lines = append(lines, status, muted.Render(strings.Repeat("─", w)), theme.accent.Render(help))
	for i, line := range lines {
		lines[i] = "  " + clip(line, w)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) warnings(s deployment.Status) []string {
	var alerts []string
	if s.Pending {
		alerts = append(alerts, "Unfinished operation · inspect live services before retrying")
	}
	if s.StateIssue != "" {
		alerts = append(alerts, s.StateIssue)
	}
	if s.Drift {
		alerts = append(alerts, "Drift · running image differs from the saved release")
	}
	resources := s.Model.Resources()
	for _, d := range m.catalog.Deployments {
		if d.ID == s.ID {
			continue
		}
		for _, key := range m.status[d.ID].Model.Resources() {
			if slices.Contains(resources, key) {
				alerts = append(alerts, "Check shared "+key+" with "+d.ID)
			}
		}
	}
	return alerts
}

func (m *Model) menuView(w int) []string {
	theme := paletteFor(m.selected)
	title := map[screen]string{actions: "Actions", console: "Console · select a replica", restart: "Restart · select services"}[m.screen]
	if m.screen == componentActions {
		i, _ := m.currentComponent()
		title = clean(i.Label()) + " · Actions"
	}
	rows := []string{theme.accent.Render(clean(m.title())), "", bright.Render(title)}
	opts, cursor := m.menuSelection()
	start, end := window(len(opts), cursor, m.height-9)
	for i := start; i < end; i++ {
		o := opts[i]
		label := clean(o.label)
		if m.screen == actions || m.screen == componentActions {
			label = pair(label, muted.Render(o.key), w-4)
		}
		rows = append(rows, theme.selected(label, i == cursor, w))
	}
	return rows
}

func (m *Model) details(s deployment.Status) string {
	lines := []string{value("Project", s.Project), value("Settings", s.Path), value("Release", strings.Join(s.ReleaseServices, ", ")), value("Wait", s.WaitTimeout.String()), value("State", s.StateDir+"/releases/"+s.Project+".json")}
	for _, p := range s.Compose {
		lines = append(lines, value("Compose", p))
	}
	if s.Issue != "" {
		lines = append(lines, clean(s.Issue))
	}
	for _, w := range m.warnings(s) {
		lines = append(lines, clean(w))
	}
	now := time.Now()
	for _, i := range s.Instances {
		deployed, up := componentTimes(i, now)
		lines = append(lines, "", clean(i.Label()+"   "+i.Status+" "+i.Health), clean(i.Ref), clean(i.ImageID))
		lines = append(lines, "Deployed (UTC) "+deployed+"   Uptime "+up)
		for _, v := range i.Mounts {
			lines = append(lines, clean("  "+v.Label()))
		}
	}
	if s.Saved != nil {
		lines = append(lines, "", "Saved "+lastDeploy(s)+" UTC", s.Saved.Digest)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) previewText() string {
	p := m.plan
	lines := []string{"Endpoint    " + p.Host, "Services    " + strings.Join(p.Services, ", "), "Running     " + p.Target.Running + "  " + short(p.Target.Digest)}
	if p.Request.Action == deployment.Restart {
		for _, i := range p.Target.Instances {
			if slices.Contains(p.Services, i.Service) && i.Status != "running" {
				lines = append(lines, "Will start  "+i.Label()+" · "+i.Status)
			}
		}
	} else {
		if p.Source != nil {
			lines = append(lines, "From        "+p.Source.ID)
		}
		lines = append(lines, "Selected    "+p.Tag+"   "+p.Target.Model.Repository, p.Digest, "Compose     "+p.Target.Model.Declared, "Wait        "+p.Target.WaitTimeout.String()+" · running / healthy")
		for _, dep := range p.Dependencies {
			lines = append(lines, "Also start  "+dep+" · "+p.Target.Model.Services[dep].Image)
		}
		lines = append(lines, p.Ports...)
		if len(p.Pending) > 0 {
			lines = append(lines, "Pending Compose changes · "+strings.Join(p.Pending, ", "))
		}
		lines = append(lines, p.Mounts...)
		lines = append(lines, "Only Twice reads your saved release. YAML stays unchanged.")
	}
	lines = append(lines, m.warnings(p.Target)...)
	if p.Target.Absent() {
		return cleanLines(append(lines, "Creates containers and networks. Existing volumes may be reused."))
	}
	return cleanLines(append(lines, "Services may be briefly unavailable."))
}

// Helpers

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func clip(s string, w int) string { return ansi.Truncate(s, max(1, w), "…") }

func pad(s string, w int) string {
	t := clip(s, w)
	return t + strings.Repeat(" ", max(0, w-ansi.StringWidth(t)))
}

func pair(a, b string, w int) string {
	b = clip(b, w/2)
	return pad(a, w-ansi.StringWidth(b)) + b
}

func window(n, index, limit int) (int, int) {
	limit = max(1, limit)
	from := min(max(0, index-limit/2), max(0, n-limit))
	return from, min(n, from+limit)
}

func short(id string) string {
	if len(id) > 19 {
		return id[:19] + "…"
	}
	return id
}

func dot(s string) string {
	switch s {
	case "healthy", "running", "completed":
		return good.Render("● " + s)
	case "loading", "absent", "stopped":
		return muted.Render("○ " + s)
	default:
		return warn.Render("◆ " + s)
	}
}

func value(label, s string) string { return muted.Render(pad(label, 13)) + clean(s) }

func cleanLines(lines []string) string {
	for i, v := range lines {
		lines[i] = clean(v)
	}
	return strings.Join(lines, "\n")
}
