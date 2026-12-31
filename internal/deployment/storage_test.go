package deployment

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
)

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
