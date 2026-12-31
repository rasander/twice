package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/rasander/twice/internal/deploylog"
)

type commandTrace struct {
	log      *deploylog.Log
	started  time.Time
	progress bool
	partial  []byte
	overflow bool
	reason   string
}

var (
	plainArg     = regexp.MustCompile(`^[a-zA-Z0-9_@%+=:,./-]+$`)
	progressLine = regexp.MustCompile(`^(?:(?:Container|Image|Network|Volume|Service) )?[a-zA-Z0-9_./:-]+(?:@sha256:[a-f0-9]{64})? (?:Pulling|Pulled|Creating|Created|Starting|Started|Recreating|Recreated|Restarting|Restarted|Stopping|Stopped|Running|Waiting|Healthy|Unhealthy|Exited|Error)$`)
)

// Write accepts Docker progress, never arbitrary process output. A warning
// or daemon error can contain an expanded environment value or signed URL.
func (t *commandTrace) Write(data []byte) (int, error) {
	for _, b := range data {
		switch {
		case b == '\n' || b == '\r':
			t.flush()
		case len(t.partial) >= 4096:
			t.overflow = true
		default:
			t.partial = append(t.partial, b)
		}
	}
	return len(data), nil
}

// Private

func (t *commandTrace) flush() {
	defer func() { t.partial = t.partial[:0]; t.overflow = false }()
	if len(t.partial) == 0 || t.overflow {
		return
	}
	line := strings.Join(strings.Fields(string(t.partial)), " ")
	if t.progress && progressLine.MatchString(line) {
		t.log.Add(deploylog.Output, line)
	} else if t.reason == "" {
		t.reason = diagnostic(line)
	}
}

func (t *commandTrace) finish(ctx context.Context, err error) {
	t.flush()
	duration := time.Since(t.started).Round(time.Millisecond)
	if err == nil && ctx.Err() == nil {
		t.log.Add(deploylog.Success, fmt.Sprintf("exit 0 · %s", duration))
		return
	}
	result := "could not run command"
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		result = exit.ProcessState.String()
		if code := exit.ExitCode(); code >= 0 {
			result = fmt.Sprintf("exit %d", code)
		}
	}
	switch ctx.Err() {
	case context.Canceled:
		result = "cancelled"
	case context.DeadlineExceeded:
		result = "timed out"
	}
	if t.reason != "" {
		result += " · " + t.reason
	}
	t.log.Add(deploylog.Failure, fmt.Sprintf("%s · %s", result, duration))
}

// Helpers

func traceCommand(log *deploylog.Log, call Invocation, op string) *commandTrace {
	if call.Dir != "" {
		log.Add(deploylog.Output, "cwd  "+quoteArg(call.Dir))
	}
	if len(call.Input) > 0 {
		log.Add(deploylog.Output, "stdin  "+imageOverride(call.Input))
	}
	args := []string{"docker"}
	for _, arg := range call.Args {
		args = append(args, quoteArg(arg))
	}
	log.Add(deploylog.Command, strings.Join(args, " "))
	return &commandTrace{log: log, started: time.Now(), progress: op == "compose restart" || op == "compose pull" || op == "compose up"}
}

func quoteArg(s string) string {
	if plainArg.MatchString(s) {
		return s
	}
	if strings.ContainsAny(s, "\n\r\t") {
		return strconv.Quote(s)
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// Only the canonical, image-only Compose override may be displayed on stdin.
func imageOverride(data []byte) string {
	const omitted = "[input omitted]"
	var overlay struct {
		Services map[string]struct{ Image string }
	}
	if json.Unmarshal(data, &overlay) != nil || len(overlay.Services) == 0 {
		return omitted
	}
	images := make(map[string]string, len(overlay.Services))
	for service, spec := range overlay.Services {
		if !plainArg.MatchString(service) {
			return omitted
		}
		if _, err := name.ParseReference(spec.Image); err != nil {
			return omitted
		}
		images[service] = spec.Image
	}
	if !bytes.Equal(Override(images), data) {
		return omitted
	}
	return string(data)
}

func diagnostic(line string) string {
	line = strings.ToLower(line)
	switch {
	case strings.Contains(line, "unauthorized"), strings.Contains(line, "denied: requested access"), strings.Contains(line, "pull access denied"):
		return "registry access denied · check docker login"
	case strings.Contains(line, "manifest unknown"), strings.Contains(line, "manifest not found"):
		return "manifest unavailable"
	case strings.Contains(line, "no matching manifest"):
		return "no image for this platform"
	case strings.Contains(line, "unhealthy"), strings.Contains(line, "health check failed"):
		return "container health check failed"
	case strings.Contains(line, "port is already allocated"), strings.Contains(line, "address already in use"):
		return "host port already in use"
	case strings.Contains(line, "no space left"):
		return "no space left on device"
	case strings.Contains(line, "permission denied"):
		return "permission denied"
	case strings.Contains(line, "cannot connect to the docker daemon"), strings.Contains(line, "connection refused"):
		return "connection refused"
	case strings.Contains(line, "timed out"), strings.Contains(line, "deadline exceeded"):
		return "timed out"
	case strings.Contains(line, "toomanyrequests"), strings.Contains(line, "too many requests"):
		return "registry rate limit"
	}
	return ""
}
