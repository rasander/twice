package ui

import (
	"bytes"
	"strings"
	"sync"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The subprocess writes independently of rendering. Retain a bounded tail.
type logBuffer struct {
	mu       sync.Mutex
	tail     []byte
	revision int
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tail = append(b.tail, p...)
	if n := len(b.tail) - 128*1024; n > 0 {
		if cut := bytes.IndexByte(b.tail[n-1:], '\n'); cut >= 0 {
			n += cut
		}
		b.tail = b.tail[n:]
	}
	b.revision++
	return len(p), nil
}

// Private

func (m *Model) openLogs(service string) tea.Cmd {
	s := m.status[m.selected]
	if err := m.engine.Current(s.Deployment); err != nil {
		m.notice = err.Error()
		return nil
	}
	m.enter(logs)
	b := &logBuffer{}
	m.lines = b
	m.logRevision = 0
	m.logService = service
	m.follow = true
	ctx, visit, docker := m.page, m.visit, m.engine.Docker
	return func() tea.Msg { return streamed{visit, docker.Follow(ctx, s.Deployment, service, b)} }
}

func (m *Model) refreshLogs() {
	b := m.lines
	b.mu.Lock()
	if m.logRevision == b.revision {
		b.mu.Unlock()
		return
	}
	m.logRevision = b.revision
	data := string(b.tail)
	b.mu.Unlock()
	data = strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return ' '
	}, ansi.Strip(data))
	m.view.SetContent(data)
	if m.follow {
		m.view.GotoBottom()
	}
}
