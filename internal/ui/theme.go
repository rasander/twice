package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type palette struct {
	production           bool
	badge, accent, focus lipgloss.Style
}

var (
	badge           = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#10191d"))
	standardPalette = palette{
		badge:  badge.Background(lipgloss.Color("#84e5c4")),
		accent: lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true),
		focus:  lipgloss.NewStyle().Background(lipgloss.Color("#203a40")).Foreground(lipgloss.Color("#c3fff4")).Bold(true),
	}
	productionPalette = palette{
		production: true,
		badge:      badge.Background(lipgloss.Color("#ffac54")),
		accent:     lipgloss.NewStyle().Foreground(lipgloss.Color("#ffac54")).Bold(true),
		focus:      lipgloss.NewStyle().Background(lipgloss.Color("#703514")).Foreground(lipgloss.Color("#fff0da")).Bold(true),
	}
)

// Private

func (p *palette) header(w int, id, host, socket string) (string, string) {
	_, env, _ := strings.Cut(id, "/")
	label := ""
	if env != "" {
		// Reserve the environment before truncating a long hostname or socket path.
		label = "  " + p.badge.Render(" "+clip(strings.ToUpper(env), w/3-2)+" ")
	}
	left := p.badge.Render(" twice ") + "  " + bright.Render(clean(host))
	space := w - ansi.StringWidth(label)
	socket = clean(socket)
	socketWidth := max(space/3, space-ansi.StringWidth(left)-2)
	if excess := ansi.StringWidth(socket) - socketWidth; excess > 0 {
		socket = ansi.TruncateLeft(socket, excess+1, "…")
	}
	top := pad(left, space-ansi.StringWidth(socket)-2) + "  " + muted.Render(socket) + label
	if p.production {
		return top, p.accent.Render(strings.Repeat("═", w))
	}
	return top, muted.Render(strings.Repeat("─", w))
}

func (p *palette) selected(text string, on bool, w int) string {
	if on {
		return p.focus.Render(pad(" › "+clean(ansi.Strip(text)), w))
	}
	return "   " + clip(text, w-3)
}

func (p *palette) section(title, hint string, w int, active bool) string {
	rule := strings.Repeat("─", max(0, w-ansi.StringWidth(title)-ansi.StringWidth(hint)-2))
	style := bright
	if active {
		style = p.accent
	}
	return style.Render(title) + muted.Render(" "+rule+" "+hint)
}

func (p *palette) confirmation(accept bool) string {
	label, style := "Confirm", warn.Bold(true)
	if p.production {
		label, style = "Confirm PRODUCTION", p.badge
	}
	if accept {
		return "  Cancel     " + style.Render("▶ [ "+label+" ]")
	}
	return p.accent.Render("▶ [ Cancel ]") + "     " + label
}

// Helpers

func paletteFor(id string) *palette {
	_, env, _ := strings.Cut(id, "/")
	if strings.EqualFold(env, "production") || strings.EqualFold(env, "prod") {
		return &productionPalette
	}
	return &standardPalette
}
