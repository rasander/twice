package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/rasander/twice/internal/compose"
)

// Private

func (m *Model) measure() tea.Cmd {
	if m.fetching {
		return nil
	}
	m.nextStats = time.Now().Add(3 * time.Second)
	var instances []compose.Instance
	if m.screen == dashboard {
		// One scoped Docker stats call covers the list, even as the cursor moves.
		for _, d := range m.catalog.Deployments {
			instances = append(instances, m.status[d.ID].Instances...)
		}
	} else {
		instances = m.status[m.selected].Instances
	}
	if !slices.ContainsFunc(instances, func(i compose.Instance) bool { return i.Status == "running" }) {
		m.metrics = nil
		m.metricError = ""
		return nil
	}
	m.fetching = true
	ctx, visit, docker := m.page, m.visit, m.engine.Docker
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		metrics, err := docker.Stats(ctx, instances)
		return measured{visit, metrics, err}
	}
}

func (m *Model) onMeasured(msg measured) {
	if msg.visit != m.visit {
		return
	}
	m.fetching = false
	m.metrics = make(map[string]compose.Stat, len(msg.metrics))
	for _, metric := range msg.metrics {
		m.metrics[metric.ID] = metric
	}
	m.metricError = ""
	if msg.err != nil {
		m.metricError = msg.err.Error()
	}
	if m.screen == stats {
		m.view.SetContent(m.statsText())
	}
}

func (m *Model) statsText() string {
	out := []string{"SERVICE / REPLICA           CPU           MEMORY", ""}
	for _, i := range m.status[m.selected].Instances {
		if metric, ok := m.metricFor(i); ok {
			out = append(out, pad(i.Label(), 28)+pad(metric.CPUPerc, 14)+metric.MemUsage+"  "+metric.MemPerc)
		}
	}
	if len(out) == 2 {
		return "Waiting for running containers…"
	}
	return cleanLines(out)
}

func (m *Model) metricFor(i compose.Instance) (compose.Stat, bool) {
	if i.Status != "running" || i.ID == "" {
		return compose.Stat{}, false
	}
	stat, ok := m.metrics[i.ID]
	if !ok && len(i.ID) > 12 {
		stat, ok = m.metrics[i.ID[:12]]
	}
	return stat, ok
}

func (m *Model) usageFor(items []compose.Instance) (string, string) {
	var total, memory float64
	cpuOK, memoryOK := true, true
	units := map[string]float64{"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40}
	seen := false
	for _, i := range items {
		if i.Status != "running" {
			continue
		}
		metric, ok := m.metricFor(i)
		if !ok {
			if m.fetching {
				return "…", "…"
			}
			return "—", "—"
		}
		seen = true
		v, err := strconv.ParseFloat(strings.TrimSuffix(metric.CPUPerc, "%"), 64)
		cpuOK = cpuOK && err == nil
		total += v
		raw, _, _ := strings.Cut(metric.MemUsage, "/")
		raw = strings.TrimSpace(raw)
		number := strings.TrimRightFunc(raw, unicode.IsLetter)
		amount, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
		factor, ok := units[raw[len(number):]]
		memoryOK = memoryOK && ok && err == nil && amount >= 0
		memory += amount * factor
	}
	if !seen {
		return "—", "—"
	}
	cpu, mem := "—", "—"
	if cpuOK {
		cpu = fmt.Sprintf("%.1f%%", total)
	}
	if memoryOK {
		mem = sizeText(uint64(memory))
	}
	return cpu, mem
}

// Helpers

// Leave space for a decimal and the unit in the nine-column MEM field.
func sizeText(bytes uint64) string {
	value := float64(bytes) / (1 << 20)
	for _, unit := range []string{"MiB", "GiB", "TiB"} {
		if value < 1000 || unit == "TiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= 1024
	}
	return "—"
}
