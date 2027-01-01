// Package ui implements Twice's keyboard-driven terminal dashboard.
package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deployment"
	"github.com/rasander/twice/internal/registry"
)

type screen int

const (
	dashboard screen = iota
	unmanaged
	overview
	releases
	actions
	componentActions
	restart
	console
	info
	helpScreen
	stats
	logs
	preview
	confirm
	previewLog
	applying
	operationResult
	history
)

type Model struct {
	ctx               context.Context
	root              context.Context
	stopRoot          context.CancelFunc
	page              context.Context
	stopPage          context.CancelFunc
	engine            deployment.Engine
	host              string
	width, height     int
	gen, visit, frame int
	catalog           config.Catalog
	ready             bool
	failure, notice   string
	status            map[string]deployment.Status
	reading           map[string]bool
	scans             chan struct{}
	nextScan          time.Time
	machine           *deployment.Host
	readingHost       bool
	unmanagedOffset   int
	openDeployments   map[string]bool
	childOffset       int
	// Only the update loop writes selection and view state.
	screen, back                     screen
	selected, filter, tagFilter, tag string
	editing, showSummary             bool
	menuChoice                       string
	overviewCursor                   int
	componentFocus                   bool
	componentID                      string
	viaMenu                          bool
	tags                             []string
	releaseRows                      []registry.Release
	tagPinned, rowsDirty             bool
	nextTag                          int
	tagBusy, forceScan               bool
	tagError                         string
	tagScan                          registry.Scan
	failedTags                       int
	loading                          map[string]bool
	lookupError                      string
	retryAt                          time.Time
	plan                             deployment.Plan
	accept                           bool
	operation                        operationView
	view                             viewport.Model
	metrics                          map[string]compose.Stat
	fetching                         bool
	metricError                      string
	nextStats                        time.Time
	lines                            *logBuffer
	logService                       string
	follow                           bool
	logRevision                      int
}

type tick time.Time

type loaded struct {
	gen           int
	catalog       config.Catalog
	docker        compose.Client
	err, localErr error
	reopen        string
}

type inspected struct {
	gen    int
	status deployment.Status
}

type hostRead struct {
	gen  int
	host deployment.Host
}

type listed struct {
	visit int
	tags  []string
	scan  registry.Scan
	err   error
}

type resolved struct {
	visit int
	tag   string
	image registry.Metadata
	also  []string
	err   error
}

type measured struct {
	visit   int
	metrics []compose.Stat
	err     error
}

type planned struct {
	visit int
	plan  deployment.Plan
	err   error
}

type finished struct {
	visit int
	err   error
}

type streamed struct {
	visit int
	err   error
}

type applied struct {
	visit int
	err   error
}

func New(ctx context.Context, path string) *Model {
	host, _ := os.Hostname()
	v := viewport.New()
	v.SoftWrap = true
	return &Model{
		ctx:             ctx,
		host:            host,
		engine:          deployment.Engine{Path: path, Registry: &registry.Client{}},
		view:            v,
		scans:           make(chan struct{}, 4),
		openDeployments: make(map[string]bool),
		showSummary:     true,
		width:           80,
		height:          24,
	}
}

func (m *Model) Init() tea.Cmd { return tea.Batch(clockTick(), m.reload()) }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.sizeView()
		m.scrollUnmanaged(0, false)
		if (m.screen == logs || m.screen == applying || m.screen == preview) && m.follow {
			m.view.GotoBottom()
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case loaded:
		return m, m.onLoaded(msg)
	case inspected:
		return m, m.onInspected(msg)
	case hostRead:
		if msg.gen == m.gen {
			m.readingHost = false
			m.machine = &msg.host
			m.scrollUnmanaged(0, false)
		}
	case listed:
		if msg.visit != m.visit {
			return m, nil
		}
		m.tagBusy = false
		if msg.err != nil {
			if errors.Is(msg.err, registry.ErrRateLimit) {
				m.retryAt = m.engine.Registry.Limits(m.status[m.selected].Model.Repository).RetryAt
			}
			m.tagError = msg.err.Error()
			return m, nil
		}
		m.tags = msg.tags
		m.tagScan = msg.scan
		if m.tagScan.Pending == nil {
			m.tagScan = registry.Uncached(m.tags)
		}
		for _, verified := range m.tagScan.Checked {
			if !verified {
				m.failedTags++
			}
		}
		m.rebuildReleases()
		return m, m.loadImages()
	case resolved:
		if msg.visit == m.visit {
			return m, m.onResolved(msg)
		}
	case measured:
		m.onMeasured(msg)
	case planned:
		if msg.visit != m.visit {
			return m, nil
		}
		if msg.err != nil {
			m.endOperation(msg.err)
			return m, nil
		}
		m.plan = msg.plan
		m.showConfirmation()
	case applied:
		if msg.visit == m.visit {
			// Ignore any inspections that started before the operation.
			m.gen++
			clear(m.reading)
			m.readingHost = false
			m.machine = nil
			m.back = overview
			m.endOperation(msg.err)
			return m, m.scan()
		}
	case historyLoaded:
		if msg.visit == m.visit {
			m.operation.attempts = msg.attempts
			if msg.err != nil {
				m.operation.result = "Cannot read deployment log"
				m.operation.failed = true
			} else {
				m.showAttempt(0)
			}
		}
	case finished:
		if msg.visit == m.visit {
			note := "Console closed"
			if msg.err != nil {
				note = "Console exited · " + msg.err.Error()
			}
			return m, m.returnToPage(note)
		}
	case streamed:
		if msg.visit == m.visit {
			m.notice = "Log stream closed"
			if msg.err != nil {
				m.notice = msg.err.Error()
			}
		}
	case tick:
		m.frame++
		now := time.Time(msg)
		cmds := []tea.Cmd{clockTick()}
		if m.ready && now.After(m.nextScan) && m.screen != applying {
			cmds = append(cmds, m.scan())
		}
		if m.screen == releases {
			if m.rowsDirty {
				m.rebuildReleases()
			}
			if !m.retryAt.IsZero() && !now.Before(m.retryAt) {
				m.retryAt = time.Time{}
				if m.tagError != "" {
					cmds = append(cmds, m.openReleases(m.forceScan))
				} else {
					cmds = append(cmds, m.loadImages())
				}
			}
		}
		if (m.screen == stats || m.screen == dashboard || m.screen == overview) && !m.fetching && now.After(m.nextStats) {
			cmds = append(cmds, m.measure())
		}
		if m.screen == logs && m.follow {
			m.refreshLogs()
		}
		if m.screen == preview || m.screen == applying {
			m.refreshOperation()
		}
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

// Private

func (m *Model) onLoaded(msg loaded) tea.Cmd {
	if msg.gen != m.gen {
		return nil
	}
	m.ready = true
	if msg.err != nil {
		m.failure = msg.err.Error()
		return nil
	}
	m.engine.Docker = msg.docker
	m.catalog = msg.catalog
	if client, ok := m.engine.Registry.(*registry.Client); ok && m.catalog.StateDir != "" {
		dir := filepath.Join(m.catalog.StateDir, "cache", "registry")
		if client.CacheDir != dir {
			m.engine.Registry = &registry.Client{CacheDir: dir, Keychain: client.Keychain}
		}
	}
	if msg.localErr != nil {
		m.notice = msg.localErr.Error()
	}
	for _, d := range m.catalog.Deployments {
		s := deployment.Status{Deployment: d, Health: "loading", Running: "—"}
		if d.Issue != "" {
			s.Health = "invalid"
		} else if msg.localErr != nil {
			s.Health = "offline"
			s.Issue = m.notice
		}
		m.status[d.ID] = s
	}
	for id := range m.openDeployments {
		if _, ok := m.status[id]; !ok {
			delete(m.openDeployments, id)
		}
	}
	m.ensureSelection()
	if msg.reopen != "" && msg.reopen == m.selected {
		return tea.Batch(m.openOverview(), m.scan())
	}
	return m.scan()
}

func (m *Model) onInspected(msg inspected) tea.Cmd {
	if msg.gen != m.gen {
		return nil
	}
	s := msg.status
	delete(m.reading, s.ID)
	if m.screen == applying {
		return nil
	}
	prev := m.status[s.ID]
	m.status[s.ID] = s
	if m.screen == dashboard && len(prev.Instances) == 0 && len(s.Instances) > 0 {
		m.nextStats = time.Time{}
	}
	if s.ID != m.selected {
		return nil
	}
	if m.componentFocus && (m.screen == overview || m.screen == componentActions) {
		if _, found := m.currentComponent(); !found {
			m.componentFocus = false
			m.componentID = ""
			if m.screen == componentActions {
				return m.returnToPage("Component changed · choose a component again")
			}
		}
	}
	switch m.screen {
	case actions, componentActions, console, restart:
		if _, idx := m.menuSelection(); idx < 0 {
			return m.returnToPage("Selection changed · choose an action again")
		}
	case overview:
		if len(s.Instances) > 0 && len(prev.Instances) == 0 {
			return m.measure()
		}
	case stats:
		m.view.SetContent(m.statsText())
	case info:
		m.view.SetContent(m.details(s))
	case releases:
		if s.Model.Repository != prev.Model.Repository || imagePlatform(s) != imagePlatform(prev) {
			return m.openReleases(false)
		}
	}
	return nil
}

func (m *Model) reload() tea.Cmd {
	var reopen string
	if m.screen == overview {
		reopen = m.selected
	}
	if m.stopRoot != nil {
		m.stopRoot()
	}
	m.root, m.stopRoot = context.WithCancel(m.ctx)
	m.gen++
	m.enter(dashboard)
	m.ready = false
	m.failure = ""
	m.reading = map[string]bool{}
	m.readingHost = false
	m.machine = nil
	m.childOffset = 0
	m.status = map[string]deployment.Status{}
	m.catalog = config.Catalog{}
	m.metrics = nil
	m.metricError = ""
	m.tags = nil
	m.releaseRows = nil
	gen, path, ctx := m.gen, m.engine.Path, m.root
	return func() tea.Msg {
		c, err := config.Load(path)
		if err != nil {
			return loaded{gen: gen, err: err}
		}
		local, localErr := compose.Local(ctx)
		return loaded{gen: gen, catalog: c, docker: local, localErr: localErr, reopen: reopen}
	}
}

func (m *Model) enter(s screen) {
	if m.stopPage != nil {
		m.stopPage()
	}
	m.visit++
	m.page, m.stopPage = context.WithCancel(m.root)
	m.screen = s
	switch s {
	case dashboard:
		m.nextScan = time.Time{}
		m.nextStats = time.Time{}
		m.componentFocus = false
		m.componentID = ""
		m.overviewCursor = 0
		m.back = dashboard
	case unmanaged:
		m.unmanagedOffset = 0
		m.back = dashboard
	case overview, releases:
		m.back = s
	}
	m.editing = false
	m.fetching = false
	m.accept = false
	m.notice = ""
	m.view.SetContent("")
	m.view.GotoTop()
	m.sizeView()
}

func (m *Model) sizeView() {
	m.view.SetWidth(max(1, m.width-6))
	m.view.SetHeight(max(1, m.height-10))
}

func (m *Model) scan() tea.Cmd {
	m.nextScan = time.Now().Add(6 * time.Second)
	if !m.ready || m.failure != "" {
		return nil
	}
	var cmds []tea.Cmd
	ctx, e, gen := m.root, m.engine, m.gen
	if (m.screen == dashboard || m.screen == unmanaged) && !m.readingHost {
		m.readingHost = true
		catalog := m.catalog
		cmds = append(cmds, func() tea.Msg {
			return hostRead{gen: gen, host: e.ReadHost(ctx, catalog)}
		})
	}
	if m.screen == unmanaged || e.Docker.Host == "" {
		return tea.Batch(cmds...)
	}
	for _, d := range m.catalog.Deployments {
		if d.Issue != "" || m.reading[d.ID] {
			continue
		}
		m.reading[d.ID] = true
		slots := m.scans
		cmds = append(cmds, func() tea.Msg {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return nil
			}
			return inspected{gen, e.Read(ctx, d)}
		})
	}
	return tea.Batch(cmds...)
}

func (m *Model) ids() []string {
	var ids []string
	for _, d := range m.catalog.Deployments {
		if contains(d.ID+" "+d.Project, m.filter) {
			ids = append(ids, d.ID)
		}
	}
	return ids
}

func (m *Model) ensureSelection() {
	ids := m.ids()
	if !slices.Contains(ids, m.selected) {
		m.selectID(at(ids, 0))
	}
}

func (m *Model) selectID(id string) {
	if id == m.selected {
		return
	}
	m.selected = id
	m.childOffset = 0
	m.tag = ""
	m.tagPinned = false
	m.tagFilter = ""
	m.tags = nil
	m.releaseRows = nil
	m.notice = ""
}

func (m *Model) openOverview() tea.Cmd {
	if m.componentFocus {
		if _, ok := m.currentComponent(); !ok {
			m.componentFocus = false
			m.componentID = ""
		}
	}
	m.enter(overview)
	return m.measure()
}

func (m *Model) returnToPage(note string) tea.Cmd {
	var cmd tea.Cmd
	switch m.back {
	case releases:
		cmd = m.openReleases(false)
	case overview:
		cmd = m.openOverview()
	default:
		m.enter(dashboard)
	}
	m.notice = note
	return cmd
}

func (m *Model) openConsole(id string) tea.Cmd {
	s := m.status[m.selected]
	idx := slices.IndexFunc(s.Instances, func(i compose.Instance) bool { return i.ID == id && i.Status == "running" })
	if idx < 0 {
		m.notice = "Console needs a running container"
		return nil
	}
	if err := m.engine.Current(s.Deployment); err != nil {
		m.notice = err.Error()
		return nil
	}
	visit := m.visit
	cmd := m.engine.Docker.Console(m.page, s.Deployment, s.Instances[idx])
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return finished{visit, err} })
}

func (m *Model) title() string {
	return fmt.Sprintf("%s  /  %s", m.selected, m.status[m.selected].Project)
}

// Helpers

func clockTick() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg { return tick(t) })
}

func contains(s, filter string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(filter))
}

func at(items []string, i int) string {
	if len(items) == 0 {
		return ""
	}
	return items[max(0, min(i, len(items)-1))]
}
