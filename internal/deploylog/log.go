// Package deploylog records a bounded, chronological log for one operation.
package deploylog

import (
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Kind string

const (
	Phase   Kind = "phase"
	Command Kind = "command"
	Output  Kind = "output"
	Success Kind = "success"
	Failure Kind = "failure"
)

type Event struct {
	At   time.Time `json:"at"`
	Kind Kind      `json:"kind"`
	Text string    `json:"text"`
}

// Docker's output readers and the TUI access a log concurrently. A nil
// recorder keeps unrelated inventory and stats polling out of the log.
type Log struct {
	mu       sync.Mutex
	events   []Event
	revision int
	size     int
}

func (l *Log) Add(kind Kind, text string) {
	if l == nil {
		return
	}
	const limit = 128 * 1024
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	if len(text) > limit {
		text = "[oversized entry omitted]"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, Event{At: time.Now().UTC(), Kind: kind, Text: text})
	l.revision++
	l.size += len(text)
	for l.size > limit || len(l.events) > 1024 {
		l.size -= len(l.events[0].Text)
		l.events[0] = Event{}
		l.events = l.events[1:]
	}
}

func (l *Log) Snapshot(since int) ([]Event, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revision == since {
		return nil, since
	}
	events := slices.Clone(l.events)
	if l.revision > len(events) {
		events = append([]Event{{At: events[0].At, Kind: Output, Text: "Earlier entries omitted"}}, events...)
	}
	return events, l.revision
}
