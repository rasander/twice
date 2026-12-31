package compose

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/rasander/twice/internal/config"
)

type Volume struct {
	Name string
}

type VolumeOptions struct {
	Subpath string
}

type Mount struct {
	Type, Source, Target string
	Volume               VolumeOptions
	ReadOnly             bool `json:"read_only"`
	Anonymous, FromImage bool `json:"-"`
}

func (m Mount) Label() string {
	source := cmp.Or(m.Source, m.Type)
	if m.Type == "volume" {
		source = cmp.Or(m.Source, "anonymous")
		if m.Volume.Subpath != "" {
			source += " (subpath " + m.Volume.Subpath + ")"
		}
	}
	return source + " → " + m.Target
}

type Dependency struct {
	Condition string
	Required  *bool
}

func (d Dependency) Optional() bool { return d.Required != nil && !*d.Required }

func (d Dependency) Ready(i Instance) bool {
	switch d.Condition {
	case "service_completed_successfully":
		return i.Status == "exited" && i.ExitCode == 0
	case "service_healthy":
		return i.Status == "running" && i.Health == "healthy"
	default:
		return i.Ready()
	}
}

type Service struct {
	Image, Platform  string
	Scale            *int
	Deploy           struct{ Replicas *int }
	Volumes          []Mount
	Configs, Secrets []Mount
	Ports            []struct {
		HostIP              string `json:"host_ip"`
		Published, Protocol string
		Target              int
	}
	Depends map[string]Dependency `json:"depends_on"`
}

func (s Service) Replicas() int {
	if s.Scale != nil {
		return *s.Scale
	}
	if s.Deploy.Replicas != nil {
		return *s.Deploy.Replicas
	}
	return 1
}

type Model struct {
	Name                              string
	Services                          map[string]Service
	Volumes                           map[string]Volume
	Configs, Secrets                  map[string]struct{ File string }
	Repository, Declared, Hash, Shape string `json:"-"`
}

func (c Client) Config(ctx context.Context, d config.Deployment, override []byte) (Model, error) {
	raw, err := c.compose(ctx, d, override, "config", "--format", "json")
	if err != nil {
		return Model{}, fmt.Errorf("%w · check files and interpolation for %s", err, d.Project)
	}
	var m Model
	var full map[string]any
	if json.Unmarshal(raw, &m) != nil || m.Name != d.Project || json.Unmarshal(raw, &full) != nil {
		return Model{}, errors.New("invalid Compose model or project name")
	}
	// Include interpolated inputs in the stale-plan check without retaining the environment.
	m.Hash = hash(full)
	services, _ := full["services"].(map[string]any)
	for _, svc := range d.ReleaseServices {
		obj, _ := services[svc].(map[string]any)
		image := m.Services[svc].Image
		ref, err := name.ParseReference(image)
		if err != nil || obj == nil {
			return Model{}, fmt.Errorf("%s must exist and declare a registry image", svc)
		}
		repo := ref.Context().Name()
		declared := ref.Identifier()
		// The registry parser supplies "latest" even when YAML declares no tag.
		if !strings.Contains(path.Base(image), ":") {
			declared = "untagged"
		}
		if m.Repository == "" {
			m.Repository = repo
			m.Declared = declared
		}
		if repo != m.Repository {
			return Model{}, errors.New("release_services must share an image repository")
		}
		if m.Declared != declared {
			m.Declared = "mixed"
		}
		delete(obj, "image")
	}
	m.Shape = hash(full)
	return m, nil
}

func Override(images map[string]string) []byte {
	services := map[string]map[string]string{}
	for svc, image := range images {
		services[svc] = map[string]string{"image": image}
	}
	b, _ := json.Marshal(map[string]any{"services": services})
	return b
}

func (c Client) Candidate(ctx context.Context, d config.Deployment, m Model, image string) ([]byte, error) {
	images := map[string]string{}
	for _, name := range d.ReleaseServices {
		images[name] = image
	}
	overlay := Override(images)
	after, err := c.Config(ctx, d, overlay)
	if err != nil {
		return nil, err
	}
	if after.Shape != m.Shape {
		return nil, errors.New("release override changed other Compose settings")
	}
	for _, svc := range d.ReleaseServices {
		if after.Services[svc].Image != image {
			return nil, fmt.Errorf("image override failed for %s", svc)
		}
	}
	return overlay, nil
}

// Pending compares the on-disk service configuration against the running
// configuration with the existing image substituted, isolating non-image edits.
func (c Client) Pending(ctx context.Context, d config.Deployment, instances []Instance) []string {
	images := map[string]string{}
	for _, i := range instances {
		if slices.Contains(d.ReleaseServices, i.Service) {
			images[i.Service] = i.Ref
		}
	}
	data, err := c.compose(ctx, d, Override(images), "config", "--hash", strings.Join(d.ReleaseServices, ","))
	if err != nil {
		return []string{"could not compare service settings"}
	}
	hashes := map[string]string{}
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			hashes[f[0]] = f[1]
		}
	}
	var pending []string
	for _, i := range instances {
		if _, ok := images[i.Service]; ok && (i.ConfigHash == "" || hashes[i.Service] != i.ConfigHash) && !slices.Contains(pending, i.Service) {
			pending = append(pending, i.Service)
		}
	}
	return pending
}

func (m Model) Source(v Mount) string {
	if v.Type == "volume" {
		return m.Volumes[v.Source].Name
	}
	return v.Source
}

// Compose implements file-backed configs and secrets as read-only binds.
// Only retain their file paths, never the contents.
func (m Model) Storage(service string) []Mount {
	s := m.Services[service]
	var mounts []Mount
	for _, v := range s.Volumes {
		if v.Type == "volume" || v.Type == "bind" {
			v.Source = m.Source(v)
			mounts = append(mounts, v)
		}
	}
	addFile := func(file, target string) {
		if file != "" {
			mounts = append(mounts, Mount{Type: "bind", Source: file, Target: target, ReadOnly: true})
		}
	}
	for _, config := range s.Configs {
		target := path.Join("/", cmp.Or(config.Target, config.Source))
		addFile(m.Configs[config.Source].File, target)
	}
	for _, secret := range s.Secrets {
		target := cmp.Or(secret.Target, secret.Source)
		if !path.IsAbs(target) {
			target = path.Join("/run/secrets", target)
		}
		addFile(m.Secrets[secret.Source].File, target)
	}
	return mounts
}

func (m Model) Resources() []string {
	var keys []string
	for _, svc := range m.Services {
		for _, v := range svc.Volumes {
			if s := m.Source(v); s != "" && (v.Type == "volume" || v.Type == "bind") {
				keys = append(keys, v.Type+" "+s)
			}
		}
		for _, p := range svc.Ports {
			if p.Published != "" && p.Published != "0" {
				keys = append(keys, "port "+p.Published+"/"+p.Protocol)
			}
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// Helpers

func hash(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
