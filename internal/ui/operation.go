package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rasander/twice/internal/deploylog"
	"github.com/rasander/twice/internal/deployment"
	"github.com/rasander/twice/internal/state"
)

type operationView struct {
	log                  *deploylog.Log
	revision             int
	title, phase, result string
	scope                string
	failed               bool
	attempts             []state.Attempt
	index                int
}

type historyLoaded struct {
	visit    int
	attempts []state.Attempt
	err      error
}

// Private

func (m *Model) prepare(r deployment.Request) tea.Cmd {
	s := m.status[m.selected]
	if err := s.Fresh(); err != nil {
		m.notice = err.Error()
		return nil
	}
	r.Deployment = s.Deployment
	if r.Action == deployment.Deploy {
		if m.tag == "" || !slices.Contains(m.tags, m.tag) {
			return nil
		}
		r.Tag = m.tag
		r.ExpectedDigest = m.tagScan.Images[m.tag].Digest
		m.tagPinned = true
	}
	m.enter(preview)
	m.operation = operationView{log: new(deploylog.Log), title: string(r.Action), phase: "Preparing preview"}
	m.follow = true
	m.operation.log.Add(deploylog.Phase, "Preview · "+string(r.Action)+" · "+s.ID)
	ctx, visit, e := m.page, m.visit, m.engine
	e.Docker.Log = m.operation.log
	return func() tea.Msg { p, err := e.Preview(ctx, r); return planned{visit, p, err} }
}

func (m *Model) apply() tea.Cmd {
	m.enter(applying)
	m.follow = true
	m.operation.revision = 0
	m.refreshOperation()
	m.operation.phase = "Starting"
	ctx, visit, p, e := m.page, m.visit, m.plan, m.engine
	e.Docker.Log = m.operation.log
	return func() tea.Msg { return applied{visit, e.Execute(ctx, p, nil)} }
}

func (m *Model) showConfirmation() {
	m.enter(confirm)
	m.operation.scope = strings.Join(m.plan.Services, ", ")
	if m.plan.Tag != "" {
		m.operation.scope += " · " + m.plan.Tag + "  " + short(m.plan.Digest)
	}
	m.view.SetContent(m.previewText())
}

func (m *Model) refreshOperation() {
	op := &m.operation
	if op.log == nil {
		return
	}
	events, revision := op.log.Snapshot(op.revision)
	if revision == op.revision {
		return
	}
	op.revision = revision
	for _, event := range slices.Backward(events) {
		if event.Kind == deploylog.Phase {
			op.phase = event.Text
			break
		}
	}
	m.view.SetContent(formatEvents(events))
	if m.follow {
		m.view.GotoBottom()
	}
}

func (m *Model) endOperation(err error) {
	op := &m.operation
	op.result = "Verified · " + op.title + " complete"
	if err != nil {
		op.failed = true
		op.result = "Failed · " + err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(m.page.Err(), context.Canceled) {
			op.result = "Cancelled · check live status for partial changes"
		}
		op.log.Add(deploylog.Failure, op.result)
	}
	// Keep the viewport, including the operator's scroll position, after exit.
	m.refreshOperation()
	m.screen = operationResult
}

func (m *Model) openHistory() tea.Cmd {
	m.enter(history)
	m.operation = operationView{result: "Reading deployment history…"}
	visit, s := m.visit, m.status[m.selected]
	return func() tea.Msg {
		store, err := state.New(s.StateDir)
		if err != nil {
			return historyLoaded{visit: visit, err: err}
		}
		attempts, err := store.Recent(s.Project, s.ID)
		return historyLoaded{visit, attempts, err}
	}
}

func (m *Model) showAttempt(index int) {
	op := &m.operation
	if len(op.attempts) == 0 {
		op.result = "No recorded operations"
		return
	}
	op.index = max(0, min(index, len(op.attempts)-1))
	a := op.attempts[op.index]
	op.title = fmt.Sprintf("%d/%d · %s UTC · %s %s", op.index+1, len(op.attempts), timestamp(a.Started), a.Action, a.Tag)
	op.failed = a.Result != "verified"
	op.result = a.Result + " · " + strings.Join(a.Services, ", ")
	if !a.Finished.IsZero() {
		op.result += " · " + a.Finished.Sub(a.Started).Round(time.Millisecond).String()
	}
	text := formatEvents(a.Events)
	if text == "" {
		text = "No command details were recorded for this operation."
	}
	m.view.SetContent(text)
	m.view.GotoBottom()
}

func (m *Model) operationKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "left":
		if m.screen == history {
			m.showAttempt(m.operation.index + 1)
			return nil
		}
	case "right":
		if m.screen == history {
			m.showAttempt(m.operation.index - 1)
			return nil
		}
	case "l":
		if m.screen == previewLog {
			m.showConfirmation()
		}
		if m.screen == operationResult {
			return m.openHistory()
		}
		return nil
	}
	return m.viewerKey(msg)
}

func (m *Model) operationBody(w int) ([]string, string) {
	op := m.operation
	title := pair(paletteFor(m.selected).accent.Render(clean(m.title())), bright.Render("Deployment log · UTC"), w)
	sub := clean(op.title)
	hint := "↑↓ scroll   q/esc back"
	switch m.screen {
	case preview, applying:
		sub = m.spinner() + " " + clean(op.phase)
		if m.screen == applying && m.page.Err() != nil {
			sub = m.spinner() + " Cancelling · checking result"
		}
		hint = "↑↓ scroll   f follow   q/esc cancel"
		if m.screen == applying {
			hint = "↑↓ scroll   f follow   ctrl+c interrupt"
		}
		if !m.follow {
			sub = pair(sub, warn.Render("paused"), w)
		}
	case previewLog:
		sub = "Preview commands · " + sub
		hint = "↑↓ scroll   l/q/esc return to confirmation"
	case operationResult:
		hint = "↑↓ scroll   l history   q/esc back"
	case history:
		if len(op.attempts) > 1 {
			hint = "↑↓ scroll   ← older   → newer   q/esc back"
		}
	}
	result := clean(op.result)
	switch {
	case op.failed:
		result = danger.Render(result)
	case m.screen == operationResult:
		result = good.Render(result)
	default:
		result = muted.Render(result)
	}
	return []string{title, sub, muted.Render(clean(op.scope)), m.view.View(), result}, hint
}

// Helpers

func formatEvents(events []deploylog.Event) string {
	var lines []string
	for _, event := range events {
		text := clean(event.Text)
		switch event.Kind {
		case deploylog.Phase:
			text = bright.Render("◆ " + text)
		case deploylog.Command:
			text = bright.Render("$ " + text)
		case deploylog.Success:
			text = good.Render("✓ ") + text
		case deploylog.Failure:
			text = danger.Render("× " + text)
		default:
			text = muted.Render("  " + text)
		}
		lines = append(lines, muted.Render(event.At.UTC().Format("15:04:05"))+"  "+text)
	}
	return strings.Join(lines, "\n")
}
