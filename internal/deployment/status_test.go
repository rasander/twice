package deployment

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/state"
)

func TestRunningSinceTracksTheNewestReleaseReplica(t *testing.T) {
	now := time.Now().UTC()
	s := Status{ReleaseServices: []string{"web", "worker"}, Instances: []compose.Instance{
		{Service: "redis", Status: "running", StartedAt: now},
		{Service: "web", Index: 1, Status: "running", StartedAt: now.Add(-time.Hour)},
		{Service: "web", Index: 2, Status: "running", StartedAt: now.Add(-5 * time.Minute)},
		{Service: "worker", Status: "running", StartedAt: now.Add(-30 * time.Minute)},
	}}
	assert.Equal(t, now.Add(-5*time.Minute), s.RunningSince())
	s.Instances[3].StartedAt = now.Add(-time.Minute)
	assert.Equal(t, now.Add(-time.Minute), s.RunningSince())
	s.Instances[3].Status = "exited"
	assert.True(t, s.RunningSince().IsZero())
	s.Instances = s.Instances[:3]
	assert.True(t, s.RunningSince().IsZero())
}

func TestStatusTracksLiveImages(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	var lookups []string
	docker := compose.Client{Host: "unix:///fake", Run: func(_ context.Context, call compose.Invocation) ([]byte, error) {
		lookups = append(lookups, call.Args[len(call.Args)-1])
		return []byte(`[{"ID":"image1","Os":"linux","Architecture":"arm64"}]`), nil
	}}
	replica := compose.Instance{Service: "web", ID: "one", ImageID: "image1", Status: "running", Ref: "example.com/app@" + digest, Index: 1}
	other := replica
	other.ID, other.Index = "two", 2
	inspect := func(items ...compose.Instance) Status {
		s := Status{ReleaseServices: []string{"web"}, Model: compose.Model{Repository: "example.com/app", Services: map[string]compose.Service{"web": {}}}, Instances: items}
		s.Saved = &state.Release{Target: s.Target(), Digest: digest, Tag: "v1.0.0"}
		s.summarize(t.Context(), docker)
		return s
	}
	assert.Equal(t, "absent", inspect().Health)
	assert.True(t, inspect(replica, other).Verified)
	assert.Equal(t, []string{"example.com/app@" + digest}, lookups)
	other.Health = "unhealthy"
	assert.Equal(t, "degraded", inspect(replica, other).Health)
	assert.False(t, inspect(replica, other).Verified)
	other.Status = "exited"
	assert.Equal(t, "stopped", inspect(other).Health)
	other.Status, other.ImageID = "running", "image2"
	assert.Equal(t, "mixed", inspect(replica, other).Running)
	assert.True(t, inspect(other).Drift)
}

func TestFirstDeploymentRequiresAnEmptyProjectAndVerifiedReplicas(t *testing.T) {
	s := Status{
		Health: "unavailable",
		Model: compose.Model{
			Repository: "index.docker.io/library/busybox",
			Services: map[string]compose.Service{
				"web":   {Image: "busybox", Depends: map[string]compose.Dependency{"redis": {}}},
				"redis": {Image: "redis"},
			},
		},
	}
	require.Error(t, s.Fresh())
	s.Health = "absent"
	require.NoError(t, s.Fresh())
	p := Plan{Target: s, Services: []string{"web"}, Dependencies: []string{"redis"}}
	web := compose.Instance{Service: "web", Status: "running", ImageID: "selected", Ref: "busybox"}
	redis := compose.Instance{Service: "redis", Status: "running"}
	assert.Error(t, verify(p, []compose.Instance{redis}, "selected"))
	assert.Error(t, verify(p, []compose.Instance{web}, "selected"))
	assert.Error(t, verify(p, []compose.Instance{web, redis}, "wrong"))
	assert.NoError(t, verify(p, []compose.Instance{web, redis}, "selected"))
}

func TestDependencyConditionsAndReplicaCounts(t *testing.T) {
	web := compose.Instance{Service: "web", Status: "running", ImageID: "selected", Ref: "example.com/shop:v1"}
	helper := compose.Instance{Service: "helper", Status: "running", Index: 1}
	stopped := compose.Instance{Service: "helper", Status: "exited", Index: 2}
	check := func(condition string, count int, helpers ...compose.Instance) error {
		model := compose.Model{Repository: "example.com/shop", Services: map[string]compose.Service{
			"web":    {Depends: map[string]compose.Dependency{"helper": {Condition: condition}}},
			"helper": {Scale: &count},
		}}
		p := Plan{Target: Status{Health: "absent", Model: model}, Services: []string{"web"}, Dependencies: []string{"helper"}}
		return verify(p, append([]compose.Instance{web}, helpers...), web.ImageID)
	}
	assert.Error(t, check("service_started", 1, stopped))
	assert.NoError(t, check("service_completed_successfully", 1, stopped))
	assert.Error(t, check("service_healthy", 1, helper))
	helper.Health = "healthy"
	assert.ErrorContains(t, check("service_healthy", 2, helper), "replica count")
	assert.ErrorContains(t, check("service_healthy", 2, helper, stopped), "not ready")
	second := helper
	second.Index = 2
	assert.NoError(t, check("service_healthy", 2, helper, second))
}

func TestPromotionRequiresSuccessfulJobsAndReadyHelpers(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	docker := compose.Client{Host: "unix:///test", Run: func(context.Context, compose.Invocation) ([]byte, error) {
		return []byte(`[{"ID":"image","Os":"linux","Architecture":"amd64"}]`), nil
	}}
	model := compose.Model{Repository: "example.com/shop", Services: map[string]compose.Service{
		"web": {Depends: map[string]compose.Dependency{
			"migrate": {Condition: "service_completed_successfully"},
			"cache":   {Condition: "service_healthy"},
		}},
		"cache": {}, "migrate": {},
	}}
	target := Status{Model: model, Platform: "linux/amd64", ReleaseServices: []string{"web"}}
	web := compose.Instance{ID: "one", Service: "web", Ref: model.Repository + "@" + digest, ImageID: "image", Status: "running"}
	job := compose.Instance{Service: "migrate", Status: "exited"}
	cache := compose.Instance{Service: "cache", Status: "running", Health: "healthy"}
	inspect := func(helpers ...compose.Instance) Status {
		s := Status{ID: "shop/staging", Model: model, ReleaseServices: []string{"web"}, Instances: append([]compose.Instance{web}, helpers...)}
		s.Saved = &state.Release{Target: s.Target(), Digest: digest, Tag: "v1"}
		s.summarize(t.Context(), docker)
		return s
	}
	source := inspect(job, cache)
	assert.Equal(t, "running", source.Health)
	assert.NoError(t, target.CanPromote(source))
	assert.Error(t, target.CanPromote(inspect(cache)))
	assert.Error(t, target.CanPromote(inspect(job, cache, compose.Instance{Service: "migrate", Status: "exited", ExitCode: 1})))
	job.Status = "running"
	assert.Error(t, target.CanPromote(inspect(job, cache)))
	job.Status = "exited"
	cache.Health = "unhealthy"
	assert.Error(t, target.CanPromote(inspect(job, cache)))
	cache.Status, cache.Health = "exited", ""
	assert.Error(t, target.CanPromote(inspect(job, cache)))
}

func TestStorageAndHelperIdentity(t *testing.T) {
	mount := compose.Mount{Type: "volume", Source: "uploads", Target: "/uploads"}
	helper := compose.Instance{Service: "db", ID: "db1", Status: "running"}
	web := compose.Instance{ID: "first", Service: "web", Status: "running", Ref: "example.com/shop:v1", Mounts: []compose.Mount{mount}}
	p := Plan{Services: []string{"web"}, Target: Status{Instances: []compose.Instance{helper, web}, Model: compose.Model{
		Repository: "example.com/shop",
		Services:   map[string]compose.Service{"web": {Volumes: []compose.Mount{mount}}},
		Volumes:    map[string]compose.Volume{"uploads": {Name: "uploads"}},
	}}}
	require.NoError(t, p.planUpdate())
	p.Target.Model.Volumes["uploads"] = compose.Volume{Name: "other"}
	require.ErrorContains(t, p.planUpdate(), "storage changed")
	p.Target.Model.Volumes["uploads"] = compose.Volume{Name: "uploads"}
	now := slices.Clone(p.Target.Instances)
	now[1].ImageID = "new"
	assert.NoError(t, verify(p, now, "new"))
	now[0].ID = "replaced"
	assert.ErrorContains(t, verify(p, now, "new"), "replacement")
	assert.ErrorContains(t, verify(p, now[:1], "new"), "count")
}
