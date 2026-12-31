// Package deployment joins the operator's catalog, observed containers and release records.
package deployment

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/registry"
	"github.com/rasander/twice/internal/state"
)

type Engine struct {
	Path     string
	Docker   compose.Client
	Registry registry.Registry
}

type Status struct {
	config.Deployment
	Model                             compose.Model
	Instances                         []compose.Instance
	Saved                             *state.Release
	StateIssue                        string
	Pending                           bool
	Health, Running, Digest, Platform string
	Verified, Drift                   bool
}

func (s Status) Target() state.Target {
	return state.Target{Deployment: s.ID, Project: s.Project, Repository: s.Model.Repository, Services: s.ReleaseServices}
}

// Only a successful inspection of an empty project can enable a first deploy.
func (s Status) Absent() bool {
	return s.Health == "absent" && s.Issue == "" && len(s.Instances) == 0 && s.Model.Repository != ""
}

func (s Status) Counts() map[string]int {
	counts := map[string]int{}
	for _, i := range s.Instances {
		counts[i.Service]++
	}
	return counts
}

// Only target existing containers of configured services. Compose may also
// report orphaned services from an older version of the project.
func (s Status) RestartableServices() []string {
	counts := s.Counts()
	var services []string
	for name := range s.Model.Services {
		if counts[name] > 0 && name != "" && !strings.HasPrefix(name, "-") {
			services = append(services, name)
		}
	}
	slices.Sort(services)
	return services
}

// RunningSince is the start of the current uninterrupted run of the release
// group. A newer helper container has no bearing on the application's uptime.
func (s Status) RunningSince() time.Time {
	var since time.Time
	running := allReplicas(s.Instances, s.ReleaseServices, func(i compose.Instance) bool {
		if i.StartedAt.After(since) {
			since = i.StartedAt
		}
		return i.Status == "running" && !i.StartedAt.IsZero()
	})
	if !running {
		return time.Time{}
	}
	return since
}

func (s Status) GroupReady() bool {
	return s.Issue == "" && allReplicas(s.Instances, s.ReleaseServices, compose.Instance.Ready)
}

// Release services must be running. Helpers can also be one-shot jobs,
// but must satisfy every consumer's declared condition.
func (s Status) ComponentReady(i compose.Instance) bool {
	if slices.Contains(s.ReleaseServices, i.Service) {
		return i.Ready()
	}
	dependency := false
	for _, svc := range s.Model.Services {
		if spec, ok := svc.Depends[i.Service]; ok {
			if !spec.Ready(i) {
				return false
			}
			dependency = true
		}
	}
	return dependency || i.Ready()
}

func (e Engine) Read(ctx context.Context, d config.Deployment) Status {
	s := Status{Deployment: d, Health: "invalid", Running: "—"}
	if d.Issue != "" {
		return s
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	var err error
	s.Model, err = e.Docker.Config(ctx, d, nil)
	if err != nil {
		s.Issue = err.Error()
		return s
	}
	store, err := state.New(d.StateDir)
	if err != nil {
		s.Issue = err.Error()
		return s
	}
	saved, err := store.Load(s.Target())
	if err == nil {
		s.Saved = &saved
	} else if !errors.Is(err, fs.ErrNotExist) {
		s.StateIssue = fmt.Sprintf("Check %s/releases/%s.json · saved release unreadable or target changed", d.StateDir, d.Project)
	}
	if s.Pending, err = store.Pending(d.Project); err != nil {
		s.StateIssue = "Cannot inspect operation state in " + d.StateDir
	}
	s.Instances, err = e.Docker.Instances(ctx, d)
	if err != nil {
		s.Issue = err.Error()
		s.Health = "unavailable"
		return s
	}
	s.summarize(ctx, e.Docker)
	return s
}

func (s Status) Fresh() error {
	if s.Issue != "" {
		return errors.New(s.Issue)
	}
	if len(s.Instances) == 0 && !s.Absent() {
		return errors.New("waiting for Docker inspection")
	}
	return nil
}

func (e Engine) Current(d config.Deployment) error {
	c, err := config.Load(e.Path)
	if err != nil {
		return err
	}
	current, ok := c.Find(d.ID)
	if !ok || current.Issue != "" || current.Revision != d.Revision || current.Project != d.Project || current.StateDir != d.StateDir {
		return errors.New("configuration changed · press R to reload")
	}
	return nil
}

// Private

func (s *Status) summarize(ctx context.Context, docker compose.Client) {
	if len(s.Instances) == 0 {
		s.Health = "absent"
		return
	}
	running, healthy := 0, 0
	active := map[string]bool{}
	ids := map[string]bool{}
	var primary compose.Instance
	all := true
	for _, i := range s.Instances {
		if i.Status == "running" {
			running++
			if i.Health == "healthy" {
				healthy++
			}
		}
		if s.ComponentReady(i) {
			active[i.Service] = true
		} else {
			all = false
		}
		if i.Status == "running" && slices.Contains(s.ReleaseServices, i.Service) {
			if primary.ID == "" || i.Service == s.ReleaseServices[0] {
				primary = i
			}
			ids[i.ImageID] = true
		}
	}
	for svc := range s.Model.Services {
		if !active[svc] {
			all = false
		}
	}
	switch {
	case running == 0:
		s.Health = "stopped"
	case !all:
		s.Health = "degraded"
	case healthy == running:
		s.Health = "healthy"
	default:
		s.Health = "running"
	}
	if len(ids) == 0 {
		return
	}
	if len(ids) > 1 {
		s.Running = "mixed"
		s.Drift = s.Saved != nil
		return
	}
	// Inspect the saved digest first. A match also supplies the live platform.
	if s.Saved != nil {
		pinned, err := docker.Image(ctx, s.Saved.Repository+"@"+s.Saved.Digest)
		if err == nil && s.matchesSaved(pinned.ID) {
			s.Digest, s.Platform = s.Saved.Digest, pinned.Platform()
			s.Running, s.Verified = s.Saved.Tag, s.GroupReady()
			return
		}
		s.Drift = true
	}
	s.Running = shortID(primary.ImageID)
	if ref, err := name.ParseReference(primary.Ref); err == nil {
		if strings.HasPrefix(ref.Identifier(), "sha256:") {
			s.Running = shortID(ref.Identifier())
		} else {
			s.Running = ref.Identifier() + "?"
		}
	}
	image, err := docker.Image(ctx, primary.ImageID)
	if err == nil && image.ID == primary.ImageID {
		s.Digest = image.Digest(s.Model.Repository)
		s.Platform = image.Platform()
	}
}

func (s Status) matchesSaved(imageID string) bool {
	for _, i := range s.Instances {
		if !slices.Contains(s.ReleaseServices, i.Service) {
			continue
		}
		if !matchesImage(i, imageID, s.Saved.Repository, s.Saved.Digest) {
			return false
		}
	}
	return true
}

// Helpers

// Multiple manifests can refer to one local image. An explicit digest in
// the container's creation reference must agree with the selected release.
func matchesImage(i compose.Instance, imageID, repository, digest string) bool {
	ref, err := name.ParseReference(i.Ref)
	if err != nil || ref.Context().Name() != repository || i.ImageID != imageID {
		return false
	}
	return !strings.HasPrefix(ref.Identifier(), "sha256:") || ref.Identifier() == digest
}

// A missing service must never satisfy a check on all of its replicas.
func allReplicas(instances []compose.Instance, services []string, check func(compose.Instance) bool) bool {
	for _, service := range services {
		found := false
		for _, i := range instances {
			if i.Service != service {
				continue
			}
			if !check(i) {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return len(services) > 0
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
