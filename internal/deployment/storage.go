package deployment

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/rasander/twice/internal/compose"
)

// Private

// Implicit volumes depend on the new image still declaring their paths.
func (p Plan) checkImageVolumes(image compose.Image) error {
	for _, i := range p.Target.Instances {
		if !slices.Contains(p.Services, i.Service) {
			continue
		}
		declared := p.Target.Model.Storage(i.Service)
		for _, mount := range i.Mounts {
			if _, ok := image.Config.Volumes[mount.Target]; !ok && implicitVolume(mount, declared) {
				return fmt.Errorf("new image drops storage for %s at %s · declare the volume in Compose first", i.Label(), mount.Target)
			}
		}
	}
	return nil
}

func (p Plan) verifyStorage(current compose.Instance) error {
	if p.Target.Absent() {
		return checkStorage(current, p.Target.Model.Storage(current.Service))
	}
	// Match replica numbers across recreation so anonymous volumes cannot
	// silently switch owners or be replaced with fresh volumes.
	for _, old := range p.Target.Instances {
		if old.Service == current.Service && old.Index == current.Index {
			return checkStorage(current, old.Mounts)
		}
	}
	return fmt.Errorf("cannot verify storage for new replica %s", current.Label())
}

// Helpers

// FromImage describes the old container. Compose can now explicitly
// retain that volume even if the new image drops its VOLUME declaration.
func implicitVolume(live compose.Mount, declared []compose.Mount) bool {
	return live.FromImage && !slices.ContainsFunc(declared, func(want compose.Mount) bool {
		return sameMount(want, live)
	})
}

func checkStorage(i compose.Instance, expected []compose.Mount) error {
	remaining := make(map[string]compose.Mount, len(expected))
	for _, v := range expected {
		if v.Type == "volume" || v.Type == "bind" {
			remaining[v.Target] = v
		}
	}
	for _, mount := range i.Mounts {
		if mount.Type != "volume" && mount.Type != "bind" {
			continue
		}
		want, ok := remaining[mount.Target]
		if !ok && mount.FromImage {
			continue
		}
		if !ok || !sameMount(want, mount) {
			return fmt.Errorf("storage changed for %s at %s · reconcile with Compose first", i.Label(), mount.Target)
		}
		delete(remaining, mount.Target)
	}
	for target := range remaining {
		return fmt.Errorf("missing storage for %s at %s · reconcile with Compose first", i.Label(), target)
	}
	return nil
}

func sameMount(want, live compose.Mount) bool {
	return want.Type == live.Type && want.Target == live.Target && want.ReadOnly == live.ReadOnly &&
		want.Volume.Subpath == live.Volume.Subpath && sameSource(want, live)
}

func sameSource(want, live compose.Mount) bool {
	if want.Type == "volume" && want.Source == "" {
		return live.Anonymous
	}
	if want.Source == live.Source {
		return true
	}
	// Docker Desktop can report either the macOS path or its Linux VM
	// counterpart before and after the same bind is recreated.
	if runtime.GOOS == "darwin" && want.Type == "bind" {
		a, errA := macBindPath(want.Source)
		b, errB := macBindPath(live.Source)
		return errA == nil && errB == nil && a == b
	}
	return false
}

func macBindPath(source string) (string, error) {
	if strings.HasPrefix(source, "/host_mnt/") {
		source = strings.TrimPrefix(source, "/host_mnt")
	}
	return filepath.EvalSymlinks(source)
}
