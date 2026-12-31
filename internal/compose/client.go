// Package compose delegates merging, interpolation and service lifecycle to Docker Compose.
package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deploylog"
)

type Invocation struct {
	Dir   string
	Args  []string
	Input []byte
}

type Client struct {
	Host string
	Run  func(context.Context, Invocation) ([]byte, error)
	Log  *deploylog.Log
}

func Local(ctx context.Context) (Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	host := os.Getenv("DOCKER_HOST")
	if host == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		b, err := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if err != nil {
			return Client{}, errors.New("cannot read Docker context · check Docker CLI and reload")
		}
		host = strings.TrimSpace(string(b))
	}
	if !strings.HasPrefix(host, "unix:///") || strings.ContainsAny(host, "\r\n") {
		return Client{}, errors.New("select a local Docker context with a Unix socket")
	}
	return Client{Host: host}, nil
}

func (i Instance) ConsoleCommand(d config.Deployment) []string {
	if i.Service == d.ReleaseServices[0] {
		return d.Console
	}
	return []string{"sh"}
}

func (c Client) Console(ctx context.Context, d config.Deployment, i Instance) *exec.Cmd {
	// A Compose replica index can be reused between selection and exec.
	a := []string{"--host", c.Host, "exec", "-it", i.ID}
	return c.command(ctx, Invocation{Dir: filepath.Dir(d.Compose[0]), Args: append(a, i.ConsoleCommand(d)...)})
}

func (c Client) Follow(ctx context.Context, d config.Deployment, service string, w io.Writer) error {
	a := args(d, false, "logs", "--no-color", "--tail", "200", "--follow")
	if service != "" {
		a = append(a, service)
	}
	cmd := c.command(ctx, Invocation{Dir: filepath.Dir(d.Compose[0]), Args: append([]string{"--host", c.Host}, a...)})
	cancelGroup(cmd)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		return errors.New("log stream ended · check Docker connection")
	}
	return ctx.Err()
}

func (c Client) Restart(ctx context.Context, d config.Deployment, services []string) error {
	if len(services) == 0 {
		return errors.New("restart requires explicit services")
	}
	_, err := c.compose(ctx, d, nil, append([]string{"restart", "--no-deps"}, services...)...)
	return err
}

func (c Client) Pull(ctx context.Context, d config.Deployment, overlay []byte, firstDeploy bool) error {
	a := []string{"pull", "--policy", "always"}
	if firstDeploy {
		a = append(a, "--include-deps")
	}
	_, err := c.compose(ctx, d, overlay, append(a, d.ReleaseServices...)...)
	return err
}

func (c Client) Apply(ctx context.Context, d config.Deployment, overlay []byte, counts map[string]int) error {
	timeout := int64((d.WaitTimeout-1)/time.Second) + 1
	a := []string{"up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", fmt.Sprint(timeout)}
	if len(counts) == 0 {
		// Include dependencies only when the confirmed project had no containers.
		a = append(a, "--no-recreate")
	} else {
		a = append(a, "--no-deps")
	}
	for _, svc := range d.ReleaseServices {
		if counts[svc] > 0 {
			a = append(a, "--scale", fmt.Sprintf("%s=%d", svc, counts[svc]))
		}
	}
	_, err := c.compose(ctx, d, overlay, append(a, d.ReleaseServices...)...)
	return err
}

// Private

func (c Client) command(ctx context.Context, call Invocation) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", call.Args...)
	cmd.Dir = call.Dir
	for _, v := range cmd.Environ() {
		k, _, _ := strings.Cut(v, "=")
		if strings.HasPrefix(k, "COMPOSE_") || k == "DOCKER_CONTEXT" || k == "DOCKER_TLS_VERIFY" || k == "DOCKER_HOST" {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "DOCKER_HOST="+c.Host, "COMPOSE_REMOVE_ORPHANS=false", "COMPOSE_MENU=false", "COMPOSE_IGNORE_ORPHANS=false", "COMPOSE_PROFILES=")
	if len(call.Input) > 0 {
		cmd.Stdin = bytes.NewReader(call.Input)
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (c Client) invoke(ctx context.Context, dir string, input []byte, op string, args ...string) ([]byte, error) {
	if !strings.HasPrefix(c.Host, "unix:///") {
		return nil, errors.New("no local Docker endpoint")
	}
	call := Invocation{Dir: dir, Input: input, Args: append([]string{"--host", c.Host}, args...)}
	var data []byte
	var err error
	var trace *commandTrace
	if c.Log != nil {
		trace = traceCommand(c.Log, call, op)
	}
	if c.Run != nil {
		data, err = c.Run(ctx, call)
		if trace != nil && trace.progress {
			_, _ = trace.Write(data)
		}
	} else {
		cmd := c.command(ctx, call)
		cancelGroup(cmd)
		cmd.Stderr = io.Discard
		if trace != nil {
			cmd.Stderr = trace
		}
		if trace != nil && trace.progress {
			cmd.Stdout = trace
			err = cmd.Run()
		} else {
			data, err = cmd.Output()
		}
	}
	if trace != nil {
		trace.finish(ctx, err)
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s: %w", op, ctx.Err())
	}
	// Compose warnings and errors can include interpolated secrets.
	if err != nil {
		return nil, fmt.Errorf("%s failed", op)
	}
	return data, nil
}

func (c Client) compose(ctx context.Context, d config.Deployment, override []byte, cmd ...string) ([]byte, error) {
	return c.invoke(ctx, filepath.Dir(d.Compose[0]), override, "compose "+cmd[0], args(d, len(override) > 0, cmd...)...)
}

// Helpers

// The Docker CLI spawns a Compose plugin. Cancel both processes, leaving
// interactive exec in the foreground terminal's process group.
func cancelGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func args(d config.Deployment, override bool, cmd ...string) []string {
	a := []string{"compose", "--ansi", "never", "-p", d.Project}
	for _, f := range d.Compose {
		a = append(a, "-f", f)
	}
	if override {
		a = append(a, "-f", "-")
	}
	return append(a, cmd...)
}

// Docker has emitted both arrays and one JSON object per line across versions.
func rows[T any](raw []byte) ([]T, error) {
	var result []T
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] == '[' {
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, errors.New("invalid Docker JSON array")
		}
		return result, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var item T
		err := dec.Decode(&item)
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return nil, errors.New("invalid Docker JSON stream")
		}
		result = append(result, item)
	}
}
