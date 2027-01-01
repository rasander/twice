package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/deployment"
)

// Private

func (m *Model) overviewView(w int, s deployment.Status) []string {
	items := components(s)
	theme := paletteFor(s.ID)
	app, env, _ := strings.Cut(s.ID, "/")
	title := bright.Render(app) + muted.Render(" / ") + theme.accent.Render(strings.ToUpper(env))
	if w >= 64 {
		title += muted.Render("   " + clean(s.Project))
	}
	rows := []string{pair(title, dot(s.Health), w)}
	rows = append(rows, m.summaryRows(w, s, items)...)
	now := time.Now()
	timing := muted.Render("Last deploy (UTC) ") + bright.Render(lastDeploy(s))
	if w >= 56 {
		timing = pair(timing, muted.Render("Uptime ")+bright.Render(uptime(s.RunningSince(), now)), w)
	}
	rows = append(rows, timing)
	spacious := m.height >= 20
	actionsHeight := 1 + len(primaryActions)
	// Reserve space for both panes, even on a short terminal.
	room := m.height - 5 - len(rows) - 2
	if spacious {
		room--
	}
	actionsHeight = min(actionsHeight, max(3, room-min(3, len(items))))
	active := 0
	if m.componentFocus {
		active = componentIndex(items, m.componentID)
	}
	start, end := window(len(items), active, room-actionsHeight)
	hint := fmt.Sprintf("%d total", len(items))
	if end-start < len(items) {
		hint = fmt.Sprintf("%d–%d of %d", start+1, end, len(items))
	}
	rows = append(rows, theme.section("Components", hint, w, m.componentFocus))
	rows = append(rows, muted.Render("   "+componentLine(w-3, "SERVICE", "IMAGE", "STATE", "CPU", "MEMORY", "DEPLOYED", "UPTIME")))
	if len(items) == 0 {
		rows = append(rows, muted.Render("   No components available"))
	}
	for _, i := range items[start:end] {
		rows = append(rows, m.componentRow(w, s, i, now))
	}
	if spacious {
		rows = append(rows, "")
	}
	rows = append(rows, theme.section("Actions", "l deployment log · a all actions", w, !m.componentFocus))
	lo, hi := window(len(primaryActions), m.overviewCursor, actionsHeight-1)
	for idx := lo; idx < hi; idx++ {
		o := primaryActions[idx]
		label := pad(o.label, 12) + muted.Render(actionHint(o.key, s))
		rows = append(rows, theme.selected(label, !m.componentFocus && idx == m.overviewCursor, w))
	}
	return rows
}

func (m *Model) overviewNote(s deployment.Status) string {
	if s.Issue != "" {
		return s.Issue
	}
	if warnings := m.warnings(s); len(warnings) > 0 {
		return warnings[0]
	}
	if s.Absent() {
		return "No containers yet · choose Release to start this deployment"
	}
	if m.metricError != "" {
		return m.metricError
	}
	if m.componentFocus {
		return "Enter for component actions · c console · g service logs"
	}
	return ""
}

func (m *Model) summaryRows(w int, s deployment.Status, items []compose.Instance) []string {
	cpu, mem := m.usageFor(items)
	count := readiness(s, items)
	if w < 64 || m.height < 20 {
		return []string{pair(bright.Render(clean(s.Running))+"  "+count+" ready", cpu+" CPU  "+mem, w)}
	}
	cell := (w - 3) / 4
	card := func(label, value string, width int) string {
		style := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8")).Width(width).Padding(0, 1)
		return style.Render(muted.Render(label) + "\n" + bright.Render(clip(clean(value), width-4)))
	}
	tiles := lipgloss.JoinHorizontal(lipgloss.Top,
		card("RUNNING", s.Running, w-3-cell*3), " ", card("READY", count, cell), " ",
		card("CPU", cpu, cell), " ", card("MEMORY", mem, cell))
	return strings.Split(tiles, "\n")
}

func (m *Model) componentRow(w int, s deployment.Status, i compose.Instance, now time.Time) string {
	cpu, mem := "—", "—"
	if metric, ok := m.metricFor(i); ok {
		cpu = clean(metric.CPUPerc)
		mem, _, _ = strings.Cut(clean(metric.MemUsage), " /")
	} else if m.fetching && i.Status == "running" {
		cpu, mem = "…", "…"
	}
	label, status := componentLabel(s, i)
	deployed, up := componentTimes(i, now)
	line := componentLine(w-3, label, clean(componentImage(s, i)), dot(status), cpu, mem, deployed, up)
	return paletteFor(s.ID).selected(line, m.componentFocus && componentKey(i) == m.componentID, w)
}

func (m *Model) moveComponent(delta int) {
	items := components(m.status[m.selected])
	if len(items) == 0 {
		m.componentFocus = false
		return
	}
	idx := componentIndex(items, m.componentID)
	m.componentID = componentKey(items[max(0, min(idx+delta, len(items)-1))])
}

func (m *Model) currentComponent() (compose.Instance, bool) {
	for _, i := range components(m.status[m.selected]) {
		if componentKey(i) == m.componentID {
			return i, true
		}
	}
	return compose.Instance{}, false
}

// Helpers

func componentLabel(s deployment.Status, i compose.Instance) (string, string) {
	status := i.Status
	if status == "running" && i.Health != "" {
		status = i.Health
	} else if status == "exited" && s.ComponentReady(i) {
		status = "completed"
	}
	label := i.Service
	if i.ID != "" {
		label = i.Label()
	}
	return clean(label), clean(status)
}

func readiness(s deployment.Status, items []compose.Instance) string {
	ready := 0
	for _, i := range items {
		if s.ComponentReady(i) {
			ready++
		}
	}
	return fmt.Sprintf("%d/%d", ready, len(items))
}

func components(s deployment.Status) []compose.Instance {
	byService := make(map[string][]compose.Instance)
	for name := range s.Model.Services {
		byService[name] = nil
	}
	for _, i := range s.Instances {
		byService[i.Service] = append(byService[i.Service], i)
	}
	names := slices.Clone(s.ReleaseServices)
	for name := range byService {
		if !slices.Contains(s.ReleaseServices, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names[len(s.ReleaseServices):])
	var items []compose.Instance
	for _, name := range names {
		if replicas := byService[name]; len(replicas) > 0 {
			items = append(items, replicas...)
			continue
		}
		status := "absent"
		if s.Health == "loading" {
			status = "loading"
		} else if s.Issue != "" {
			status = "unknown"
		}
		items = append(items, compose.Instance{Service: name, Ref: s.Model.Services[name].Image, Status: status})
	}
	return items
}

func componentKey(i compose.Instance) string {
	if i.ID != "" {
		return i.ID
	}
	return "missing/" + i.Service
}

func componentIndex(items []compose.Instance, key string) int {
	return max(0, slices.IndexFunc(items, func(i compose.Instance) bool { return componentKey(i) == key }))
}

func componentImage(s deployment.Status, i compose.Instance) string {
	if i.Ref == "" {
		return "—"
	}
	image := i.Ref[strings.LastIndex(i.Ref, "/")+1:]
	if s.Verified && slices.Contains(s.ReleaseServices, i.Service) {
		name, _, _ := strings.Cut(image, "@")
		name, _, _ = strings.Cut(name, ":")
		return name + ":" + s.Running
	}
	if name, digest, ok := strings.Cut(image, "@sha256:"); ok {
		return name + "@" + clip(digest, 10)
	}
	return image
}

func componentTimes(i compose.Instance, now time.Time) (string, string) {
	up := "—"
	if i.Status == "running" {
		up = uptime(i.StartedAt, now)
	}
	return timestamp(i.CreatedAt), up
}

func componentLine(w int, service, image, status, cpu, mem, deployed, up string) string {
	right := func(s string, width int) string {
		s = clip(s, width)
		return strings.Repeat(" ", width-ansi.StringWidth(s)) + s
	}
	times := ""
	if w >= 73 {
		width := 18
		if w < 82 {
			width = 12
			if _, date, ok := strings.Cut(deployed, "-"); ok {
				deployed = date
			}
		}
		times = right(deployed, width)
	}
	if w >= 55 {
		times += right(up, 8)
	}
	remaining := w - 28 - ansi.StringWidth(times)
	left := pad(service, remaining-1) + " "
	if remaining >= 23 {
		svcWidth := max(10, remaining*2/5)
		left = pad(service, svcWidth-1) + " " + pad(image, remaining-svcWidth-1) + " "
	}
	return left + pad(status, 11) + right(cpu, 7) + right(mem, 10) + times
}

func actionHint(key string, s deployment.Status) string {
	switch key {
	case "enter":
		if s.Absent() {
			return "Choose the first version"
		}
		return "Choose a version for " + strings.Join(s.ReleaseServices, ", ")
	case "r":
		if len(s.Instances) == 0 {
			return "No containers to restart"
		}
		return "All services, release group or one service"
	case "c":
		if !slices.ContainsFunc(s.Instances, func(i compose.Instance) bool { return i.Status == "running" }) {
			return "No running replicas"
		}
		return "Choose a running replica"
	case "g":
		if len(s.Instances) == 0 {
			return "No containers to read"
		}
		return "Follow all services"
	}
	return ""
}
