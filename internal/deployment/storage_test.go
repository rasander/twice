package deployment

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
)

func TestVolumeSubpathsSurvivePreviewAndVerification(t *testing.T) {
	d := config.Deployment{Project: "shop", Compose: []string{"compose.yaml"}, ReleaseServices: []string{"web"}}
	c := compose.Client{Host: "unix:///test", Run: func(_ context.Context, call compose.Invocation) ([]byte, error) {
		switch {
		case slices.Contains(call.Args, "config"):
			return []byte(`{"name":"shop","volumes":{"data":{"name":"shop_data"}},"services":{"web":{
				"image":"busybox","volumes":[{"type":"volume","source":"data","target":"/files","volume":{"subpath":"tenant/a"}}]}}}`), nil
		case slices.Contains(call.Args, "ps"):
			return []byte(`[{"ID":"123456789abc"}]`), nil
		default:
			return []byte(`[{"ID":"123456789abc","Config":{"Labels":{"com.docker.compose.project":"shop",
				"com.docker.compose.service":"web","com.docker.compose.container-number":"1"}},
				"Mounts":[{"Type":"volume","Name":"shop_data","Destination":"/files","RW":true}],
				"HostConfig":{"Mounts":[{"Type":"volume","Source":"shop_data","Target":"/files","VolumeOptions":{"Subpath":"tenant/b"}}]}
			}]`), nil
		}
	}}
	m, err := c.Config(t.Context(), d, nil)
	require.NoError(t, err)
	instances, err := c.Instances(t.Context(), d)
	require.NoError(t, err)
	require.Len(t, instances, 1)
	require.Len(t, instances[0].Mounts, 1)
	assert.Equal(t, "tenant/b", instances[0].Mounts[0].Volume.Subpath)
	p := Plan{Target: Status{Model: m, Instances: instances}, Services: d.ReleaseServices}
	assert.ErrorContains(t, p.planUpdate(), "storage changed")
	expected := m.Storage("web")
	require.Len(t, expected, 1)
	assert.Equal(t, "tenant/a", expected[0].Volume.Subpath)
	assert.Contains(t, p.Mounts, "web · shop_data (subpath tenant/a) → /files")
	assert.ErrorContains(t, p.verifyStorage(compose.Instance{Service: "web", Index: 1, Mounts: expected}), "storage changed")
	p.Target.Instances, p.Target.Health = nil, "absent"
	assert.ErrorContains(t, p.verifyStorage(instances[0]), "storage changed")
	instances[0].Mounts = expected
	assert.NoError(t, p.verifyStorage(instances[0]))
}

func TestDockerDesktopBindAliases(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS paths only")
	}
	host := compose.Mount{Type: "bind", Source: t.TempDir()}
	real, err := filepath.EvalSymlinks(host.Source)
	require.NoError(t, err)
	vm := compose.Mount{Type: "bind", Source: "/host_mnt" + real}
	assert.True(t, sameSource(host, vm))
	assert.True(t, sameSource(vm, host))
	vm.Source = "/host_mnt" + t.TempDir()
	assert.False(t, sameSource(host, vm))
}

func TestRemovedStorageBlocksPreview(t *testing.T) {
	for _, mount := range []compose.Mount{
		{Type: "volume", Source: "shop_uploads", Target: "/uploads"},
		{Type: "bind", Source: "/srv/shop", Target: "/data"},
	} {
		p := storagePlan(mount)
		p.Target.Model.Services["web"] = compose.Service{}
		assert.ErrorContains(t, p.planUpdate(), mount.Target)
	}
}

func TestVerifyStorageAfterRecreation(t *testing.T) {
	for _, mount := range []compose.Mount{
		{Type: "volume", Source: "uploads", Target: "/uploads"},
		{Type: "bind", Source: "/srv/shop", Target: "/data", ReadOnly: true},
	} {
		p := storagePlan(mount)
		require.NoError(t, p.planUpdate())
		web := p.Target.Instances[0]
		web.ID = "recreated"
		require.NoError(t, verify(p, []compose.Instance{web}, "image"))
		for _, change := range []func(*compose.Mount){
			func(m *compose.Mount) { m.Source = "other" },
			func(m *compose.Mount) { m.ReadOnly = !m.ReadOnly },
			func(m *compose.Mount) { m.Target = "/different" },
		} {
			changed := mount
			change(&changed)
			web.Mounts = []compose.Mount{changed}
			assert.ErrorContains(t, verify(p, []compose.Instance{web}, "image"), "storage")
		}
		web.Mounts = nil
		assert.ErrorContains(t, verify(p, []compose.Instance{web}, "image"), "storage")
		p.Target.Instances = nil
		p.Target.Health = "absent"
		assert.ErrorContains(t, verify(p, []compose.Instance{web}, "image"), "storage")
	}
}

func TestImageVolumesMustBeRetained(t *testing.T) {
	mount := compose.Mount{Type: "volume", Source: "generated", Target: "/data", FromImage: true, Anonymous: true}
	p := storagePlan(mount)
	p.Target.Model.Services["web"] = compose.Service{}
	require.NoError(t, p.planUpdate())
	var image compose.Image
	assert.ErrorContains(t, p.checkImageVolumes(image), "drops storage")
	image.Config.Volumes = map[string]struct{}{"/data": {}}
	require.NoError(t, p.checkImageVolumes(image))
	web := p.Target.Instances[0]
	mount.Source = "other"
	web.Mounts = []compose.Mount{mount}
	assert.ErrorContains(t, p.verifyStorage(web), "storage changed")
}

func TestExplicitVolumeCanRetainImageStorage(t *testing.T) {
	mount := compose.Mount{Type: "volume", Source: "generated", Target: "/data", FromImage: true, Anonymous: true}
	p := storagePlan(mount)
	p.Target.Model.Services["web"] = compose.Service{Volumes: []compose.Mount{{Type: "volume", Source: "existing", Target: "/data"}}}
	p.Target.Model.Volumes["existing"] = compose.Volume{Name: mount.Source}
	require.NoError(t, p.planUpdate())
	require.NoError(t, p.checkImageVolumes(compose.Image{}))
	web := p.Target.Instances[0]
	web.Mounts = []compose.Mount{{Type: "volume", Source: "generated", Target: "/data"}}
	assert.NoError(t, p.verifyStorage(web))
	web.Mounts[0].Source = "replacement"
	assert.ErrorContains(t, p.verifyStorage(web), "storage changed")
	p.Target.Model.Volumes["existing"] = compose.Volume{Name: "replacement"}
	assert.ErrorContains(t, p.planUpdate(), "storage changed")
}

func TestAnonymousDeclarationCannotReplaceANamedVolume(t *testing.T) {
	mount := compose.Mount{Type: "volume", Source: "uploads", Target: "/uploads"}
	p := storagePlan(mount)
	p.Target.Model.Services["web"].Volumes[0].Source = ""
	require.ErrorContains(t, p.planUpdate(), "storage changed")
	p.Target.Instances[0].Mounts[0].Anonymous = true
	require.NoError(t, p.planUpdate())
}

// Helpers

func storagePlan(mount compose.Mount) Plan {
	model := compose.Model{
		Repository: "example.com/shop",
		Volumes:    map[string]compose.Volume{mount.Source: {Name: mount.Source}},
		Services:   map[string]compose.Service{"web": {Volumes: []compose.Mount{mount}}},
	}
	web := compose.Instance{ID: "original", Service: "web", Index: 1, Ref: "example.com/shop:v1", Status: "running", ImageID: "image", Mounts: []compose.Mount{mount}}
	return Plan{Services: []string{"web"}, Target: Status{Model: model, Instances: []compose.Instance{web}}}
}
