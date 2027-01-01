package ui

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rasander/twice/internal/deployment"
	"github.com/rasander/twice/internal/registry"
)

// Private

// Rebuild the table after a lookup or filter change. Follow the newest
// result until the operator explicitly selects a tag, then keep that tag.
func (m *Model) rebuildReleases() {
	m.rowsDirty = false
	m.releaseRows = registry.Releases(m.tags, m.tagScan.Images)
	if m.tagFilter != "" {
		m.releaseRows = slices.DeleteFunc(m.releaseRows, func(row registry.Release) bool {
			return m.matchingTag(row) == ""
		})
	}
	if m.tagPinned && m.releaseIndex() >= 0 {
		return
	}
	m.tagPinned = false
	if m.tagFilter != "" && slices.Contains(m.tags, m.tagFilter) {
		m.tag = m.tagFilter
		return
	}
	m.tag = ""
	if len(m.releaseRows) > 0 {
		m.tag = m.matchingTag(m.releaseRows[0])
	}
}

func (m *Model) matchingTag(row registry.Release) string {
	if m.tagFilter == "" {
		return row.Tags[0]
	}
	if slices.Contains(row.Tags, m.tagFilter) {
		return m.tagFilter
	}
	for _, tag := range row.Tags {
		if contains(tag, m.tagFilter) {
			return tag
		}
	}
	return ""
}

func (m *Model) releaseIndex() int {
	return slices.IndexFunc(m.releaseRows, func(row registry.Release) bool {
		return slices.Contains(row.Tags, m.tag)
	})
}

func (m *Model) moveRelease(delta int) {
	m.notice = ""
	idx := m.releaseIndex()
	if idx < 0 {
		return
	}
	next := max(0, min(idx+delta, len(m.releaseRows)-1))
	if next != idx {
		m.tag = m.matchingTag(m.releaseRows[next])
	}
	m.tagPinned = true
}

func (m *Model) cycleAlias(forward bool) {
	m.notice = ""
	idx := m.releaseIndex()
	if idx < 0 {
		return
	}
	tags := m.releaseRows[idx].Tags
	delta := -1
	if forward {
		delta = 1
	}
	m.tag = tags[(slices.Index(tags, m.tag)+delta+len(tags))%len(tags)]
	m.tagPinned = true
}

func (m *Model) releaseNote() string {
	idx := m.releaseIndex()
	if idx >= 0 {
		tags := m.releaseRows[idx].Tags
		if len(tags) > 1 {
			return fmt.Sprintf("Enter previews %s  ·  ←/→ tag %d/%d", m.tag, slices.Index(tags, m.tag)+1, len(tags))
		}
	}
	return ""
}

func (m *Model) releaseCount() string {
	if m.tagBusy || m.tagError != "" {
		return ""
	}
	remaining := len(m.tagScan.Pending)
	cached := len(m.tags) - remaining - len(m.tagScan.Checked)
	if remaining > 0 && m.lookupError == "" {
		return fmt.Sprintf("%s %d cached · %d pending", m.spinner(), cached, remaining)
	}
	if m.failedTags > 0 {
		return fmt.Sprintf("%d cached · %d unverified", cached, m.failedTags)
	}
	if m.tagFilter != "" {
		if len(m.releaseRows) == 1 {
			return "1 matching release"
		}
		return fmt.Sprintf("%d matching releases", len(m.releaseRows))
	}
	suffix := ""
	if cached > 0 {
		suffix = fmt.Sprintf(" · %d cached", cached)
	}
	if len(m.tags) == 1 {
		return "1 tag" + suffix
	}
	if len(m.releaseRows) == 1 {
		return fmt.Sprintf("1 release · %d tags", len(m.tags)) + suffix
	}
	return fmt.Sprintf("%d releases · %d tags", len(m.releaseRows), len(m.tags)) + suffix
}

func (m *Model) openReleases(refresh bool) tea.Cmd {
	if refresh && m.screen == releases && time.Now().Before(m.retryAt) {
		return nil
	}
	if m.back != releases {
		m.tagPinned = false
	}
	m.enter(releases)
	m.forceScan = refresh
	m.tagError, m.lookupError = "", ""
	m.retryAt = time.Time{}
	m.nextTag, m.rowsDirty = 0, false
	m.tags, m.releaseRows = nil, nil
	m.tagScan, m.failedTags = registry.Scan{}, 0
	m.loading = map[string]bool{}
	selected := m.status[m.selected]
	repo := selected.Model.Repository
	m.tagBusy = repo != ""
	if repo == "" {
		return nil
	}
	var active []string
	for _, s := range m.status {
		if s.Model.Repository == repo {
			active = append(active, strings.TrimSuffix(s.Running, "?"))
			if s.Saved != nil {
				active = append(active, s.Saved.Tag)
			}
		}
	}
	ctx, visit, r := m.page, m.visit, m.engine.Registry
	platform := imagePlatform(selected)
	return func() tea.Msg {
		tags, err := r.Tags(ctx, repo, refresh)
		msg := listed{visit: visit, tags: tags, err: err}
		if err == nil {
			msg.scan = r.Snapshot(ctx, repo, platform, active...)
		}
		return msg
	}
}

func (m *Model) onResolved(msg resolved) tea.Cmd {
	delete(m.loading, msg.tag)
	switch {
	case errors.Is(msg.err, registry.ErrRateLimit):
		m.retryAt = m.engine.Registry.Limits(m.status[m.selected].Model.Repository).RetryAt
		// Leave throttled tags unresolved. Rescanning skips completed tags
		// and gives the cursor and visible rows priority again.
		m.nextTag = 0
		if m.retryAt.IsZero() {
			m.lookupError = registry.ErrRateLimit.Error()
		}
		return nil
	case errors.Is(msg.err, registry.ErrAccess):
		m.lookupError = registry.ErrAccess.Error()
	}
	delete(m.tagScan.Pending, msg.tag)
	verified := msg.err == nil && msg.image.Digest != ""
	previous := m.tagScan.Images[msg.tag].Digest
	moved := verified && previous != "" && previous != msg.image.Digest
	m.tagScan.Checked[msg.tag] = verified
	if verified {
		m.tagScan.Images[msg.tag] = msg.image
	} else {
		m.failedTags++
	}
	for _, other := range msg.also {
		if _, done := m.tagScan.Checked[other]; !done {
			m.tagScan.Pending[other] = true
			m.nextTag = 0
		}
	}
	// Regroup moved tags immediately so the running star and preview
	// always refer to the displayed digest. Batch other results per tick.
	m.rowsDirty = true
	if moved || msg.tag == m.tag || len(m.tagScan.Checked) <= 3 || len(m.loading) == 0 || m.lookupError != "" {
		m.rebuildReleases()
	}
	return m.loadImages()
}

// Only scheduled checks compete for slots. Scrolling over a cached tag
// must never trigger a request by itself.
func (m *Model) loadImages() tea.Cmd {
	if m.lookupError != "" || len(m.loading) >= len(m.tagScan.Pending) {
		return nil
	}
	s := m.status[m.selected]
	ctx, visit, client := m.page, m.visit, m.engine.Registry
	limits := client.Limits(s.Model.Repository)
	if time.Now().Before(limits.RetryAt) {
		m.retryAt = limits.RetryAt
		return nil
	}
	if len(m.loading) >= limits.Parallel {
		return nil
	}
	platform := imagePlatform(s)
	scan := m.tagScan
	var cmds []tea.Cmd
	request := func(tag string) {
		if !scan.Pending[tag] || m.loading[tag] || len(m.loading) >= limits.Parallel {
			return
		}
		m.loading[tag] = true
		cmds = append(cmds, func() tea.Msg {
			image, err := client.Describe(ctx, s.Model.Repository, tag, platform)
			var also []string
			if ctx.Err() == nil {
				also = scan.Record(tag, image, err)
			}
			return resolved{visit: visit, tag: tag, image: image, err: err, also: also}
		})
	}
	if m.tag != "" {
		request(m.tag)
	}
	for _, tag := range []string{strings.TrimSuffix(s.Running, "?"), "latest", "main"} {
		request(tag)
	}
	visible, _ := m.releasePage(s)
	for _, row := range visible {
		for _, tag := range row.Tags {
			request(tag)
		}
	}
	for m.nextTag < len(m.tags) && len(m.loading) < limits.Parallel {
		request(m.tags[m.nextTag])
		m.nextTag++
	}
	return tea.Batch(cmds...)
}

func (m *Model) releasePage(s deployment.Status) ([]registry.Release, string) {
	// Five lines of terminal chrome, five summary lines and two table headings.
	limit := m.height - 12
	alert := s.Issue
	if alert == "" && !m.retryAt.IsZero() {
		wait := max(0, time.Until(m.retryAt)+time.Second-1).Truncate(time.Second)
		alert = fmt.Sprintf("Registry rate limit · retry in %s", wait)
	}
	if alert == "" && m.lookupError != "" {
		alert = m.lookupError + " · r refresh"
	}
	if alerts := m.warnings(s); alert == "" && len(alerts) > 0 {
		alert = alerts[0]
	}
	if alert != "" {
		limit--
	}
	from, to := window(len(m.releaseRows), m.releaseIndex(), limit)
	return m.releaseRows[from:to], alert
}

func (m *Model) releaseView(w int, s deployment.Status) []string {
	theme := paletteFor(s.ID)
	saved := "none"
	if s.Saved != nil {
		saved = s.Saved.Tag + "  " + short(s.Saved.Digest)
	}
	health := dot(s.Health)
	title := clip(clean(m.title()), w-ansi.StringWidth(health)-1)
	rows := []string{pair(bright.Render(title), health, w),
		value("Running", s.Running+"  "+short(s.Digest)), value("Saved", saved), value("Compose", short(s.Model.Declared)), value("Repository", s.Model.Repository)}
	visible, alert := m.releasePage(s)
	if alert != "" {
		rows = append(rows, warn.Render(clean(alert)))
	}
	if s.Model.Repository == "" {
		return append(rows, "", value("Settings", s.Path), value("Services", strings.Join(s.ReleaseServices, ", ")))
	}
	label := "Releases"
	if s.Absent() {
		label = "Choose first release"
	}
	if m.tagFilter != "" {
		label += "  / " + clean(m.tagFilter)
	}
	rows = append(rows, pair(theme.accent.Render(label), muted.Render(m.releaseCount()), w))
	if m.tagBusy {
		return append(rows, m.spinner()+" Loading registry tags")
	}
	if m.tagError != "" {
		if !m.retryAt.IsZero() {
			return rows
		}
		return append(rows, warn.Render(clean(m.tagError)), "Press r to retry. Local actions remain available.")
	}
	if len(visible) == 0 {
		return append(rows, "No matching releases")
	}
	// The date and both tag columns stay visible down to 48 columns.
	space := w - 5 - 16 - 4 // cursor, star, date and two gaps
	detailWidth := 0
	if w >= 68 {
		detailWidth = min(44, (space-2)/3)
		space -= detailWidth + 2
	}
	tagWidth := 10
	for _, row := range visible {
		tagWidth = max(tagWidth, len(row.Tags[0]))
	}
	tagWidth = min(tagWidth, max(10, space/2))
	line := func(tag, aliases, date, detail string) string {
		text := pad(tag, tagWidth) + "  " + pad(aliases, space-tagWidth) + "  " + pad(date, 16)
		if detailWidth > 0 {
			text += "  " + detail
		}
		return text
	}
	rows = append(rows, muted.Render("     "+line("TAG", "ALIASES", "CREATED (UTC)", "DETAILS")))
	running := strings.TrimSuffix(s.Running, "?")
	ready := s.GroupReady()
	for _, row := range visible {
		tag := row.Tags[0]
		date := timestamp(row.Created)
		if row.Created.IsZero() && m.tagScan.Pending[tag] && m.lookupError == "" {
			date = "…"
		}
		marker := "  "
		if ready && m.tagScan.Checked[running] && row.Digest != "" && row.Digest == s.Digest && slices.Contains(row.Tags, running) {
			marker = good.Render("★ ")
		}
		aliases := aliasText(row.Tags[1:], m.tag, space-tagWidth)
		hint := m.releaseHint(s, row, detailWidth)
		text := marker + line(tag, aliases, date, muted.Render(hint))
		rows = append(rows, theme.selected(text, slices.Contains(row.Tags, m.tag), w))
	}
	return rows
}

func (m *Model) releaseHint(s deployment.Status, row registry.Release, width int) string {
	digest := row.Digest
	hint := registry.Group(row.Tags[0])
	for _, tag := range row.Tags {
		if verified, done := m.tagScan.Checked[tag]; done && !verified {
			return "unverified"
		}
	}
	if slices.Contains(row.Tags, s.Model.Declared) {
		hint += " · YAML"
	}
	if s.Saved != nil && slices.Contains(row.Tags, s.Saved.Tag) {
		hint += " · saved"
		if m.tagScan.Checked[s.Saved.Tag] && digest != "" && digest != s.Saved.Digest {
			hint = "tag moved"
		}
	}
	app, _, _ := strings.Cut(s.ID, "/")
	for _, d := range m.catalog.Deployments {
		other := m.status[d.ID]
		a, env, _ := strings.Cut(other.ID, "/")
		if a != app || other.Model.Repository != s.Model.Repository || !other.GroupReady() {
			continue
		}
		if digest != "" && digest == other.Digest && m.tagScan.Checked[strings.TrimSuffix(other.Running, "?")] {
			hint += " · " + env
		} else if other.ID != s.ID && digest == "" && other.Saved != nil && slices.Contains(row.Tags, other.Saved.Tag) {
			hint += " · " + env + " saved"
		}
	}
	if digest != "" {
		withDigest := hint + " · " + short(digest)
		if ansi.StringWidth(withDigest) <= width {
			return withDigest
		}
	}
	return hint
}

// Helpers

// Keep a selected alias visible even when the column cannot fit every name.
func aliasText(aliases []string, selected string, width int) string {
	text := strings.Join(aliases, ", ")
	if len(text) > width {
		if idx := slices.Index(aliases, selected); idx > 0 {
			text = strings.Join(slices.Concat(aliases[idx:], aliases[:idx]), ", ")
		}
	}
	return text
}

func imagePlatform(s deployment.Status) string {
	if len(s.ReleaseServices) > 0 {
		if platform := s.Model.Services[s.ReleaseServices[0]].Platform; platform != "" {
			return platform
		}
	}
	if s.Platform != "" {
		return s.Platform
	}
	if platform := os.Getenv("DOCKER_DEFAULT_PLATFORM"); platform != "" {
		return platform
	}
	return "linux/" + runtime.GOARCH
}
