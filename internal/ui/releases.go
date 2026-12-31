package ui

import (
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

func (m *Model) filteredTags() []string {
	if m.tagFilter == "" {
		return m.tags
	}
	var out []string
	for _, tag := range m.tags {
		if contains(tag, m.tagFilter) {
			out = append(out, tag)
		}
	}
	return out
}

func (m *Model) ensureTag() {
	filtered := m.filteredTags()
	if !slices.Contains(filtered, m.tag) {
		m.tag = at(filtered, 0)
	}
	m.peekAt = time.Now().Add(350 * time.Millisecond)
}

func (m *Model) openReleases(refresh bool) tea.Cmd {
	m.enter(releases)
	m.tagError = ""
	m.tags = nil
	m.images = map[string]registry.Metadata{}
	m.loading = map[string]bool{}
	repo := m.status[m.selected].Model.Repository
	m.tagBusy = repo != ""
	if repo == "" {
		return nil
	}
	ctx, visit, r := m.page, m.visit, m.engine.Registry
	return func() tea.Msg {
		tags, err := r.Tags(ctx, repo, refresh)
		return listed{visit, tags, err}
	}
}

func (m *Model) loadVisibleImages() tea.Cmd {
	const maxRequests = 3
	if m.tag == "" || len(m.tags) == 0 || len(m.loading) >= maxRequests || m.width < 48 || m.height < 14 {
		return nil
	}
	s := m.status[m.selected]
	visible, _, _ := m.releasePage(s)
	priority := []string{m.tag}
	if running := strings.TrimSuffix(s.Running, "?"); slices.Contains(visible, running) {
		priority = append(priority, running)
	}
	ctx, visit, client := m.page, m.visit, m.engine.Registry
	platform := imagePlatform(s)
	var cmds []tea.Cmd
	for _, tag := range append(priority, visible...) {
		if _, done := m.images[tag]; done || m.loading[tag] {
			continue
		}
		m.loading[tag] = true
		cmds = append(cmds, func() tea.Msg {
			// Metadata is optional. A failed lookup must not disable the release picker.
			image, _ := client.Describe(ctx, s.Model.Repository, tag, platform)
			return resolved{visit, tag, image}
		})
		if len(m.loading) >= maxRequests {
			break
		}
	}
	return tea.Batch(cmds...)
}

// The picker and the metadata loader share one window into the filtered tags.
func (m *Model) releasePage(s deployment.Status) ([]string, int, string) {
	// Five lines of terminal chrome, five summary lines and two table headings.
	limit := m.height - 12
	alert := s.Issue
	if alerts := m.warnings(s); alert == "" && len(alerts) > 0 {
		alert = alerts[0]
	}
	if alert != "" {
		limit--
	}
	tags := m.filteredTags()
	from, to := window(len(tags), slices.Index(tags, m.tag), limit)
	return tags[from:to], len(tags), alert
}

func (m *Model) releaseView(w int, s deployment.Status) []string {
	theme := paletteFor(s.ID)
	saved := "none"
	if s.Saved != nil {
		saved = s.Saved.Tag + "  " + short(s.Saved.Digest)
	}
	rows := []string{pair(bright.Render(clean(m.title())), dot(s.Health), w),
		value("Running", s.Running+"  "+short(s.Digest)), value("Saved", saved), value("Compose", short(s.Model.Declared)), value("Repository", s.Model.Repository)}
	visible, total, alert := m.releasePage(s)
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
	rows = append(rows, pair(theme.accent.Render(label), muted.Render(fmt.Sprintf("%d tags", total)), w))
	if m.tagBusy {
		return append(rows, m.spinner()+" Loading registry tags")
	}
	if m.tagError != "" {
		return append(rows, warn.Render(clean(m.tagError)), "Press r to retry. Local actions remain available.")
	}
	if total == 0 {
		return append(rows, "No matching releases")
	}
	tagWidth := max(10, (w-25)*2/5)
	line := func(tag, date, detail string) string {
		return pad(tag, tagWidth) + "  " + pad(date, 16) + "  " + detail
	}
	rows = append(rows, muted.Render("     "+line("TAG", "CREATED (UTC)", "DETAILS")))
	running := strings.TrimSuffix(s.Running, "?")
	ready := s.GroupReady()
	for _, tag := range visible {
		image, loaded := m.images[tag]
		date := "…"
		if loaded {
			date = timestamp(image.Created)
		}
		marker := "  "
		if ready && tag == running && image.Digest != "" && image.Digest == s.Digest {
			marker = good.Render("★ ")
		}
		hint := m.releaseHint(s, tag, image.Digest, w-tagWidth-25)
		rows = append(rows, theme.selected(marker+line(tag, date, muted.Render(hint)), m.tag == tag, w))
	}
	return rows
}

func (m *Model) releaseHint(s deployment.Status, tag, digest string, width int) string {
	hint := registry.Group(tag)
	if tag == s.Model.Declared {
		hint += " · YAML"
	}
	if s.Saved != nil && tag == s.Saved.Tag {
		hint += " · saved"
		if digest != "" && digest != s.Saved.Digest {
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
		if digest != "" && digest == other.Digest {
			hint += " · " + env
		} else if other.ID != s.ID && digest == "" && other.Saved != nil && tag == other.Saved.Tag {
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
