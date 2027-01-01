//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deployment"
	"github.com/rasander/twice/internal/registry"
	"github.com/rasander/twice/internal/state"
)

type fixture struct {
	root, prefix, repo string
	engine             deployment.Engine
}

func TestDeployAndPromote(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	e := f.engine
	catalog, err := config.Load(e.Path)
	require.NoError(t, err)
	prod, ok := catalog.Find("app/production")
	require.True(t, ok)
	stage, ok := catalog.Find("app/staging")
	require.True(t, ok)
	f.cleanupProject(t, prod)
	f.cleanupProject(t, stage)
	f.compose(t, prod, "up", "--no-build", "-d", "--wait", "--wait-timeout", "40")
	tags, err := e.Registry.Tags(ctx, f.repo, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.10.0", "v1.9.0", "broken"}, tags)
	before := e.Read(ctx, prod)
	require.NoError(t, before.Fresh())
	require.Len(t, before.Instances, 3)
	// Prime one date so the TUI's separate registry client exercises both
	// digest checks against the cache and full metadata lookups.
	cached, err := e.Registry.Describe(ctx, f.repo, "v1.9.0", before.Platform)
	require.NoError(t, err)
	require.False(t, cached.Created.IsZero())
	f.compose(t, prod, "exec", "-T", "web", "sh", "-c", "echo uploads >/uploads/marker && echo reports >/reports/marker && echo generated >/generated/marker")
	digestOne := f.deploy(t, prod, "v1.9.0")
	first, err := e.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: stage, Tag: "v1.10.0"})
	require.NoError(t, err)
	require.True(t, first.Target.Absent())
	assert.Equal(t, []string{"helper", "prepare"}, first.Dependencies)
	assert.True(t, e.Read(ctx, stage).Absent())
	require.NoError(t, e.Execute(ctx, first, f.progress(t)))
	digestTwo := first.Digest
	require.NotEqual(t, digestOne, digestTwo)
	staging := e.Read(ctx, stage)
	require.True(t, staging.Verified)
	require.Equal(t, "running", staging.Health)
	host := e.ReadHost(ctx, catalog)
	require.NotEmpty(t, host.ServerVersion)
	require.False(t, host.InventoryError)
	assert.Positive(t, host.Disk.Total)
	assert.Equal(t, len(before.Instances)+len(staging.Instances), len(host.Containers)-len(host.Unmanaged))
	foundRegistry := false
	for _, container := range host.Unmanaged {
		if container.Name == f.prefix {
			foundRegistry = true
		}
	}
	assert.True(t, foundRegistry, "the standalone test registry should appear outside the catalog")
	require.Equal(t, "prepared", f.compose(t, stage, "exec", "-T", "web", "cat", "/tenant/marker"))
	require.Equal(t, "fixture", f.compose(t, stage, "exec", "-T", "web", "cat", "/settings"))
	require.NotEmpty(t, helperID(staging))
	require.Equal(t, digestTwo, staging.Digest)
	require.Equal(t, digestOne, e.Read(ctx, prod).Digest)
	original := readFile(t, f.path("compose.yaml"))

	// Removing a live bind or volume must fail at preview, before pulling.
	for _, removed := range []string{"uploads:/uploads, ", "./fixture.txt:/fixture.txt:ro, "} {
		f.write(t, "compose.yaml", strings.Replace(string(original), removed, "", 1))
		changed, err := config.Load(e.Path)
		require.NoError(t, err)
		target, ok := changed.Find(prod.ID)
		require.True(t, ok)
		_, err = e.Preview(ctx, deployment.Request{Action: deployment.Redeploy, Deployment: target})
		require.ErrorContains(t, err, "storage changed")
	}
	f.write(t, "compose.yaml", string(original))

	// Move the public name after preview, then promote using staging's original digest.
	stale, err := e.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: prod, Tag: "v1.10.0"})
	require.NoError(t, err)
	f.docker(t, "tag", f.repo+":v1.9.0", f.repo+":v1.10.0")
	f.docker(t, "push", f.repo+":v1.10.0")
	_, err = e.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: prod, Tag: "v1.10.0", ExpectedDigest: digestTwo})
	require.ErrorContains(t, err, "tag moved")
	require.Error(t, e.Execute(ctx, stale, f.progress(t)))
	require.Equal(t, digestOne, e.Read(ctx, prod).Digest)
	promotion, err := e.Preview(ctx, deployment.Request{Action: deployment.Promote, Deployment: prod})
	require.NoError(t, err)
	require.Equal(t, digestTwo, promotion.Digest)
	created, err := time.Parse(time.RFC3339Nano, f.docker(t, "image", "inspect", "--format", "{{.Created}}", f.repo+"@"+digestOne))
	require.NoError(t, err)
	promoteFromDashboard(t, e.Path, digestTwo, created)
	// A new session should show all three tags and recheck just the
	// running digest's two names. The historical tag needs no lookup.
	reopened := &registry.Client{CacheDir: f.path("state/cache/registry")}
	_, err = reopened.Tags(ctx, f.repo, false)
	require.NoError(t, err)
	scan := reopened.Snapshot(ctx, f.repo, before.Platform, "v1.9.0")
	require.Len(t, scan.Images, 3)
	assert.Equal(t, map[string]bool{"v1.9.0": true, "v1.10.0": true}, scan.Pending)
	assert.Equal(t, digestOne, scan.Images["v1.10.0"].Digest)
	assert.True(t, created.Equal(scan.Images["v1.9.0"].Created))
	after := e.Read(ctx, prod)
	require.True(t, after.Verified)
	assert.Equal(t, digestTwo, after.Digest)
	assert.Equal(t, staging.Instances, e.Read(ctx, stage).Instances)
	assert.Equal(t, original, readFile(t, f.path("compose.yaml")))
	assert.Equal(t, "uploads\nreports", f.compose(t, prod, "exec", "-T", "web", "cat", "/uploads/marker", "/reports/marker"))
	assert.Equal(t, "reports", f.compose(t, prod, "exec", "-T", "worker", "cat", "/reports/marker"))
	assert.Equal(t, "generated", f.compose(t, prod, "exec", "-T", "web", "cat", "/generated/marker"))
	assert.Equal(t, helperID(before), helperID(after))
	stats, err := e.Docker.Stats(ctx, after.Instances)
	require.NoError(t, err)
	require.Len(t, stats, 3)

	restart, err := e.Preview(ctx, deployment.Request{Action: deployment.Restart, Deployment: prod, Service: "worker"})
	require.NoError(t, err)
	require.NoError(t, e.Execute(ctx, restart, f.progress(t)))
	restarted := e.Read(ctx, prod)
	assert.Equal(t, helperID(before), helperID(restarted))
	require.False(t, after.RunningSince().IsZero())
	assert.True(t, restarted.RunningSince().After(after.RunningSince()))
	require.NotNil(t, restarted.Saved)
	assert.Equal(t, after.Saved.VerifiedAt, restarted.Saved.VerifiedAt)
	lock, err := state.New(prod.StateDir)
	require.NoError(t, err)
	history, err := lock.Recent(prod.Project, prod.ID)
	require.NoError(t, err)
	require.Len(t, history, 3)
	restartLog, err := json.Marshal(history[0].Events)
	require.NoError(t, err)
	assert.Contains(t, string(restartLog), "restart --no-deps worker")
	assert.Contains(t, string(restartLog), "worker #1 · running")
	assert.Contains(t, string(restartLog), "exit 0")
	promotionLog, err := json.Marshal(history[1].Events)
	require.NoError(t, err)
	assert.Contains(t, string(promotionLog), "pull --policy always web worker")
	assert.Contains(t, string(promotionLog), "up -d --no-build --pull never")
	assert.Contains(t, string(promotionLog), "@"+digestTwo)
	assert.NotContains(t, string(promotionLog), "BUILD=")
	releaseLock, err := lock.Lock(prod.Project)
	require.NoError(t, err)
	assert.ErrorContains(t, e.Execute(ctx, restart, f.progress(t)), "lock")
	releaseLock()

	all, err := e.Preview(ctx, deployment.Request{Action: deployment.Restart, Deployment: prod, AllServices: true})
	require.NoError(t, err)
	require.Equal(t, []string{"helper", "web", "worker"}, all.Services)
	require.NoError(t, e.Execute(ctx, all, f.progress(t)))
	allRestarted := e.Read(ctx, prod)
	require.Len(t, allRestarted.Instances, len(restarted.Instances))
	for i, old := range restarted.Instances {
		current := allRestarted.Instances[i]
		assert.Equal(t, old.ID, current.ID)
		assert.False(t, current.CreatedAt.IsZero())
		assert.Equal(t, old.CreatedAt, current.CreatedAt)
		assert.True(t, current.StartedAt.After(old.StartedAt), current.Service)
		assert.True(t, current.Ready(), current.Service)
	}
	assert.Equal(t, staging.Instances, e.Read(ctx, stage).Instances)
	history, err = lock.Recent(prod.Project, prod.ID)
	require.NoError(t, err)
	require.NotEmpty(t, history)
	assert.Equal(t, all.Services, history[0].Services)
	allLog, err := json.Marshal(history[0].Events)
	require.NoError(t, err)
	assert.Contains(t, string(allLog), "restart --no-deps helper web worker")
	assert.Contains(t, string(allLog), "helper #1 · running")

	bad, err := e.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: prod, Tag: "broken"})
	require.NoError(t, err)
	require.Error(t, e.Execute(ctx, bad, f.progress(t)))
	history, err = lock.Recent(prod.Project, prod.ID)
	require.NoError(t, err)
	require.NotEmpty(t, history)
	assert.Equal(t, "apply failed", history[0].Result)
	badLog, err := json.Marshal(history[0].Events)
	require.NoError(t, err)
	assert.Contains(t, string(badLog), "exit 1")
	failed := e.Read(ctx, prod)
	require.NotNil(t, failed.Saved)
	assert.Equal(t, digestTwo, failed.Saved.Digest)
	assert.False(t, failed.Verified)
	recover, err := e.Preview(ctx, deployment.Request{Action: deployment.Redeploy, Deployment: prod})
	require.NoError(t, err)
	require.NoError(t, e.Execute(ctx, recover, f.progress(t)))
	assert.True(t, e.Read(ctx, prod).Verified)

	// Interrupt after the containers changed but before state can be saved.
	next, err := e.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: prod, Tag: "v1.9.0"})
	require.NoError(t, err)
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	err = e.Execute(interrupted, next, func(phase string) {
		if phase == "Verifying all replicas" {
			cancel()
		}
	})
	require.ErrorIs(t, err, context.Canceled)
	drift := e.Read(ctx, prod)
	require.NotNil(t, drift.Saved)
	assert.Equal(t, digestTwo, drift.Saved.Digest)
	require.True(t, drift.Drift)
	assert.False(t, drift.Pending)
	assert.Equal(t, digestOne, drift.Digest)

	// Editing either layer invalidates an outstanding confirmation.
	plan, err := e.Preview(ctx, deployment.Request{Action: deployment.Restart, Deployment: prod})
	require.NoError(t, err)
	f.write(t, "production.yaml", string(readFile(t, prod.Path))+"\n# edited\n")
	assert.ErrorContains(t, e.Execute(ctx, plan, f.progress(t)), "configuration changed")
}

// Private

func (f *fixture) path(name string) string { return filepath.Join(f.root, name) }

func (f *fixture) docker(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"--host", f.engine.Docker.Host}, args...)...)
	data, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		t.Logf("%s: %s", args[0], exit.Stderr)
	}
	require.NoError(t, err)
	return strings.TrimSpace(string(data))
}

func (f *fixture) compose(t *testing.T, d config.Deployment, args ...string) string {
	t.Helper()
	cmd := []string{"compose", "-p", d.Project}
	for _, file := range d.Compose {
		cmd = append(cmd, "-f", file)
	}
	return f.docker(t, append(cmd, args...)...)
}

func (f *fixture) write(t *testing.T, file, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(f.path(file), []byte(body), 0600))
}

func (f *fixture) cleanupProject(t *testing.T, d config.Deployment) {
	t.Helper()
	require.Empty(t, d.Issue)
	require.True(t, strings.HasPrefix(d.Project, f.prefix+"-"))
	t.Cleanup(func() { f.compose(t, d, "down", "--volumes", "--timeout", "1") })
}

func (f *fixture) progress(t *testing.T) func(string) { return func(s string) { t.Log(s) } }

func (f *fixture) deploy(t *testing.T, d config.Deployment, tag string) string {
	t.Helper()
	ctx := t.Context()
	p, err := f.engine.Preview(ctx, deployment.Request{Action: deployment.Deploy, Deployment: d, Tag: tag})
	require.NoError(t, err)
	require.NoError(t, f.engine.Execute(ctx, p, f.progress(t)))
	return p.Digest
}

// Helpers

func helperID(s deployment.Status) string {
	for _, i := range s.Instances {
		if i.Service == "helper" {
			return i.ID
		}
	}
	return ""
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	docker, err := compose.Local(t.Context())
	require.NoError(t, err)
	f := &fixture{root: t.TempDir(), prefix: "twice-it-" + strings.ToLower(rand.Text()[:10])}
	f.engine = deployment.Engine{Docker: docker, Registry: &registry.Client{CacheDir: f.path("state/cache/registry")}, Path: f.path("twice.yaml")}
	// A private loopback registry and isolated Docker config, never the operator's login.
	pw := rand.Text()
	cmd := exec.Command("htpasswd", "-Bni", "tester")
	cmd.Stdin = strings.NewReader(pw + "\n")
	passwd, err := cmd.Output()
	require.NoError(t, err)
	f.write(t, "htpasswd", string(passwd))
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", docker.Host)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	t.Setenv("DOCKER_CONFIG", f.root)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	bind := listener.Addr().String()
	require.NoError(t, listener.Close())
	registryID := f.docker(t, "create", "--name", f.prefix, "-p", bind+":5000", "-e", "REGISTRY_AUTH=htpasswd", "-e", "REGISTRY_AUTH_HTPASSWD_REALM=twice", "-e", "REGISTRY_AUTH_HTPASSWD_PATH=/tmp/htpasswd", "registry:2")
	t.Cleanup(func() { f.docker(t, "rm", "-fv", registryID) })
	f.docker(t, "cp", f.path("htpasswd"), registryID+":/tmp/htpasswd")
	f.docker(t, "start", registryID)
	address := f.docker(t, "port", registryID, "5000/tcp")
	require.True(t, strings.HasPrefix(address, "127.0.0.1:"))
	client := http.Client{Timeout: time.Second}
	require.Eventually(t, func() bool {
		res, err := client.Get("http://" + address + "/v2/")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusUnauthorized
	}, 15*time.Second, 250*time.Millisecond)
	f.repo = address + "/" + f.prefix
	auth := base64.StdEncoding.EncodeToString([]byte("tester:" + pw))
	cfg, err := json.Marshal(map[string]any{"auths": map[string]any{address: map[string]string{"auth": auth}}, "cliPluginsExtraDirs": []string{filepath.Join(home, ".docker", "cli-plugins")}})
	require.NoError(t, err)
	f.write(t, "config.json", string(cfg))
	id := f.docker(t, "create", "busybox:1.37.0", "sleep", "86400")
	t.Cleanup(func() { f.docker(t, "rm", "-fv", id) })
	t.Cleanup(func() {
		// Moving a tag can leave a digest-only reference in the test repository.
		refs := f.docker(t, "image", "ls", "--digests", "--filter", "reference="+f.repo+"*", "--format", "{{.Repository}}@{{.Digest}}")
		for _, ref := range strings.Fields(refs) {
			if strings.HasPrefix(ref, f.repo+"@sha256:") {
				f.docker(t, "image", "rm", ref)
			}
		}
	})
	for _, tag := range []string{"v1.9.0", "v1.10.0", "broken"} {
		image := f.repo + ":" + tag
		f.docker(t, "commit", "--change", "ENV BUILD="+tag, "--change", "VOLUME /generated", id, image)
		t.Cleanup(func() { f.docker(t, "image", "rm", image) })
		f.docker(t, "push", image)
	}
	f.write(t, "twice.yaml", fmt.Sprintf("version: 1\nstate_dir: %q\ndeployments:\n  app/production: production.yaml\n  app/staging: staging.yaml\n", f.path("state")))
	for _, env := range []string{"production", "staging"} {
		files := "compose.yaml"
		if env == "staging" {
			files += ", staging.compose.yaml"
		}
		f.write(t, env+".yaml", "project: "+f.prefix+"-"+env+"\ncompose: ["+files+"]\nrelease_services: [web, worker]\nwait_timeout: 15s\n")
	}
	f.write(t, "staging.compose.yaml", `services:
  web:
    depends_on:
      prepare:
        condition: service_completed_successfully
    volumes:
      - type: volume
        source: uploads
        target: /tenant
        volume:
          subpath: tenant
  prepare:
    image: busybox:1.37.0
    command: ["sh", "-ec", "mkdir -p /uploads/tenant && echo prepared >/uploads/tenant/marker"]
    volumes: [uploads:/uploads]
`)
	f.write(t, "fixture.txt", "fixture\n")
	f.write(t, "compose.yaml", fmt.Sprintf(`services:
  web:
    image: %s:v1.9.0
    command: ["sh", "-c", "echo web-started && exec sleep 86400"]
    depends_on: [helper]
    stop_grace_period: 1s
    volumes: [uploads:/uploads, ./fixture.txt:/fixture.txt:ro, reports:/reports]
    configs: [{source: settings, target: settings}]
    secrets: [test_secret]
  worker:
    image: %s:v1.9.0
    depends_on: [helper]
    stop_grace_period: 1s
    volumes: [reports:/reports]
    healthcheck:
      test: ["CMD-SHELL", "test $$BUILD != broken"]
      interval: 1s
      timeout: 1s
      retries: 2
  helper:
    image: busybox:1.37.0
    command: ["sleep","86400"]
    stop_grace_period: 1s
volumes:
  uploads:
  reports:
configs:
  settings:
    file: ./fixture.txt
secrets:
  test_secret:
    file: ./fixture.txt
`, f.repo, f.repo))
	return f
}
