package ui

import (
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/rasander/twice/internal/deployment"
)

type option struct{ label, key string }

const allServices = "*" // Cannot collide with a Compose service name.

var primaryActions = []option{
	{"Release", "enter"},
	{"Restart", "r"},
	{"Console", "c"},
	{"Logs", "g"},
}

// Private

func (m *Model) openMenu(target screen) {
	choices := m.options(target)
	if len(choices) == 0 {
		m.notice = "No running service"
		if target == restart {
			m.notice = "No containers to restart"
		}
		return
	}
	m.enter(target)
	m.menuChoice = choices[0].key
}

func (m *Model) menuSelection() ([]option, int) {
	choices := m.options(m.screen)
	return choices, slices.IndexFunc(choices, func(o option) bool { return o.key == m.menuChoice })
}

func (m *Model) options(target screen) []option {
	s := m.status[m.selected]
	switch target {
	case componentActions:
		i, ok := m.currentComponent()
		if !ok || i.ID == "" {
			return nil
		}
		var out []option
		if i.Status == "running" {
			out = append(out, option{"Console · " + i.Label(), "c"})
		}
		out = append(out, option{"Logs · " + i.Service, "g"})
		if slices.Contains(s.RestartableServices(), i.Service) {
			out = append(out, option{"Restart · " + i.Service + " (all replicas)", "r"})
		}
		return out
	case restart:
		services := s.RestartableServices()
		if len(services) == 0 {
			return nil
		}
		out := []option{{"All services · " + strings.Join(services, ", "), allServices}}
		if len(s.ReleaseServices) > 1 && len(services) > len(s.ReleaseServices) {
			out = append(out, option{"All release services · " + strings.Join(s.ReleaseServices, ", "), ""})
		}
		for _, svc := range services {
			out = append(out, option{svc, svc})
		}
		return out
	case console:
		var out []option
		for _, i := range components(s) {
			if i.Status == "running" {
				command := strings.Join(i.ConsoleCommand(s.Deployment), " ")
				out = append(out, option{i.Label() + "  ·  " + command, i.ID})
			}
		}
		return out
	}
	out := []option{primaryActions[0]}
	if len(s.Instances) > 0 {
		out = append(out, primaryActions[1:]...)
		out = append(out, option{"Stats", "s"})
	}
	if strings.HasSuffix(m.selected, "/production") {
		label := string(deployment.Promote)
		if err := m.promotionIssue(); err != nil {
			label = "Unavailable · " + err.Error()
		}
		out = append(out, option{label, "p"})
	}
	if s.Saved != nil {
		out = append(out, option{string(deployment.Redeploy), "v"})
	}
	return append(out, option{"Deployment log", "l"}, option{"Deployment details", "d"})
}

func (m *Model) promotionIssue() error {
	app, _, _ := strings.Cut(m.selected, "/")
	return m.status[m.selected].CanPromote(m.status[app+"/staging"])
}

func (m *Model) action(key string) tea.Cmd {
	s := m.status[m.selected]
	m.viaMenu = m.screen == actions
	switch key {
	case "enter":
		return m.openReleases(false)
	case "l":
		return m.openHistory()
	case "p":
		if err := m.promotionIssue(); err != nil {
			m.notice = err.Error()
			return nil
		}
		return m.prepare(deployment.Request{Action: deployment.Promote})
	case "v":
		return m.prepare(deployment.Request{Action: deployment.Redeploy})
	case "r":
		m.openMenu(restart)
	case "c":
		m.openMenu(console)
	case "g":
		if len(s.Instances) == 0 {
			m.notice = "No containers to read"
			return nil
		}
		return m.openLogs("")
	case "s":
		m.enter(stats)
		m.view.SetContent(m.statsText())
		return m.measure()
	case "i", "d":
		m.enter(info)
		m.view.SetContent(m.details(s))
	}
	return nil
}

func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if m.screen == applying {
		if k == "ctrl+c" {
			m.stopPage()
			return nil
		}
		return m.operationKey(msg)
	}
	if k == "ctrl+c" {
		return tea.Quit
	}
	if m.editing {
		return m.filterKey(msg)
	}
	if k == "q" {
		if m.screen == dashboard {
			return tea.Quit
		}
		return m.escape()
	}
	if m.width < 48 || m.height < 14 {
		return nil
	}
	if k == "R" {
		return m.reload()
	}
	if !m.ready || m.failure != "" {
		return nil
	}
	if k == "esc" {
		return m.escape()
	}
	delta := 0
	switch k {
	case "j", "down":
		delta = 1
	case "k", "up":
		delta = -1
	case "pgdown":
		delta = 8
	case "pgup":
		delta = -8
	}
	switch m.screen {
	case dashboard, overview, releases:
		return m.browseKey(k, delta)
	case unmanaged:
		switch k {
		case "u":
			return m.returnToPage("")
		case "r":
			return m.scan()
		}
		if delta != 0 {
			m.scrollUnmanaged(delta, k == "pgup" || k == "pgdown")
		}
		return nil
	case preview, previewLog, operationResult, history:
		return m.operationKey(msg)
	case confirm:
		return m.confirmationKey(msg)
	case actions, componentActions, restart, console:
		return m.menuKey(k, delta)
	case helpScreen, info, logs, stats:
		return m.viewerKey(msg)
	}
	return nil
}

func (m *Model) filterKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	var filter *string
	if m.screen == dashboard {
		filter = &m.filter
	} else {
		filter = &m.tagFilter
	}
	switch k {
	case "esc":
		*filter = ""
		m.editing = false
	case "enter":
		m.editing = false
	case "backspace":
		_, size := utf8.DecodeLastRuneInString(*filter)
		*filter = (*filter)[:len(*filter)-size]
	default:
		if msg.Text != "" && len(*filter) < 100 {
			*filter += msg.Text
		}
	}
	if m.screen == dashboard {
		m.ensureSelection()
	} else {
		m.notice = ""
		m.tagPinned = false
		m.rebuildReleases()
	}
	return nil
}

func (m *Model) escape() tea.Cmd {
	switch m.screen {
	case dashboard:
		if m.filter != "" {
			m.filter = ""
			m.ensureSelection()
			return nil
		}
		return tea.Quit
	case releases:
		if m.tagFilter != "" {
			m.tagFilter = ""
			m.rebuildReleases()
			return nil
		}
		return m.openOverview()
	case overview:
		m.enter(dashboard)
		return nil
	case previewLog:
		m.showConfirmation()
		return nil
	case restart, console:
		if m.viaMenu {
			m.openMenu(actions)
			return nil
		}
	}
	return m.returnToPage("")
}

func (m *Model) confirmationKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "l":
		m.enter(previewLog)
		m.follow = true
		m.operation.revision = 0
		m.refreshOperation()
	case "tab", "shift+tab", "left", "right":
		m.accept = !m.accept
	case "enter":
		if m.accept && m.view.AtBottom() {
			return m.apply()
		}
		if m.accept {
			m.notice = "Scroll to review all changes first"
			return nil
		}
		return m.returnToPage("Cancelled")
	default:
		m.view, _ = m.view.Update(msg)
	}
	return nil
}

func (m *Model) menuKey(k string, delta int) tea.Cmd {
	choices, idx := m.menuSelection()
	if idx < 0 {
		return m.returnToPage("Selection changed · choose an action again")
	}
	if delta != 0 {
		m.menuChoice = choices[max(0, min(idx+delta, len(choices)-1))].key
		return nil
	}
	if k == "enter" {
		k = m.menuChoice
		switch m.screen {
		case restart:
			if k == allServices {
				return m.prepare(deployment.Request{Action: deployment.Restart, AllServices: true})
			}
			return m.prepare(deployment.Request{Action: deployment.Restart, Service: k})
		case console:
			return m.openConsole(k)
		}
	} else if !slices.ContainsFunc(choices, func(o option) bool { return o.key == k }) {
		return nil
	}
	switch m.screen {
	case actions:
		return m.action(k)
	case componentActions:
		return m.componentAction(k)
	}
	return nil
}

func (m *Model) componentAction(k string) tea.Cmd {
	i, ok := m.currentComponent()
	if !ok || i.ID == "" {
		m.notice = "No container yet · choose Release to start the deployment"
		return nil
	}
	switch k {
	case "enter":
		m.openMenu(componentActions)
	case "c":
		return m.openConsole(i.ID)
	case "g":
		return m.openLogs(i.Service)
	case "r":
		return m.prepare(deployment.Request{Action: deployment.Restart, Service: i.Service})
	}
	return nil
}

func (m *Model) viewerKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.screen == logs && msg.String() == "tab" {
		names := []string{""}
		for _, i := range m.status[m.selected].Instances {
			if !slices.Contains(names, i.Service) {
				names = append(names, i.Service)
			}
		}
		return m.openLogs(names[(slices.Index(names, m.logService)+1)%len(names)])
	}
	live := m.screen == logs || m.screen == applying || m.screen == preview
	if live && msg.String() == "f" {
		m.follow = !m.follow
		if m.follow {
			m.view.GotoBottom()
		}
		return nil
	}
	m.view, _ = m.view.Update(msg)
	if live {
		m.follow = m.view.AtBottom()
	}
	return nil
}

func (m *Model) browseKey(k string, delta int) tea.Cmd {
	if delta != 0 {
		m.moveCursor(delta)
		return nil
	}
	switch k {
	case "?":
		m.enter(helpScreen)
		m.view.SetContent(helpText)
		return nil
	case "/":
		m.editing = m.screen != overview
		return nil
	}
	if m.screen == dashboard {
		switch k {
		case "u":
			m.enter(unmanaged)
			if m.machine == nil {
				return m.scan()
			}
			return nil
		case "+", "-":
			clear(m.openDeployments)
			if k == "+" {
				for _, d := range m.catalog.Deployments {
					m.openDeployments[d.ID] = true
				}
			}
			m.childOffset = 0
			return nil
		case "r":
			return m.scan()
		}
	}
	if m.selected == "" {
		return nil
	}
	if m.componentFocus && m.screen == overview && (k == "enter" || k == "c" || k == "g") {
		return m.componentAction(k)
	}
	switch k {
	case "space", " ":
		if m.screen == dashboard {
			m.openDeployments[m.selected] = !m.openDeployments[m.selected]
			m.childOffset = 0
		}
	case "left", "right":
		if m.screen == releases {
			m.cycleAlias(k == "right")
		} else if m.screen == dashboard {
			m.scrollChildren(k == "right")
		}
	case "tab", "shift+tab":
		if m.screen == overview {
			m.notice = ""
			m.componentFocus = !m.componentFocus
			if m.componentFocus {
				m.moveComponent(0)
			}
		}
	case "a":
		m.openMenu(actions)
	case "d":
		if m.screen == dashboard {
			m.showSummary = !m.showSummary
		} else {
			return m.action(k)
		}
	case "i", "g", "s", "c", "l":
		return m.action(k)
	case "enter":
		switch m.screen {
		case dashboard:
			return m.openOverview()
		case overview:
			return m.action(primaryActions[m.overviewCursor].key)
		case releases:
			return m.prepare(deployment.Request{Action: deployment.Deploy})
		}
	case "r":
		switch m.screen {
		case releases:
			return m.openReleases(true)
		case overview:
			return tea.Batch(m.scan(), m.measure())
		default:
			return m.scan()
		}
	}
	return nil
}

func (m *Model) moveCursor(delta int) {
	switch m.screen {
	case dashboard:
		ids := m.ids()
		m.selectID(at(ids, slices.Index(ids, m.selected)+delta))
	case overview:
		m.notice = ""
		if m.componentFocus {
			m.moveComponent(delta)
		} else {
			m.overviewCursor = max(0, min(m.overviewCursor+delta, len(primaryActions)-1))
		}
	case releases:
		m.moveRelease(delta)
	}
}
