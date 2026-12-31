package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/rasander/twice/internal/config"
)

type Instance struct {
	ExitCode                                              int
	ID, Service, Ref, ImageID, Status, Health, ConfigHash string
	Index                                                 int
	CreatedAt, StartedAt                                  time.Time
	Mounts                                                []Mount
}

type inspected struct {
	ID, Image, Created string
	Config             struct {
		Image   string
		Labels  map[string]string
		Volumes map[string]struct{}
	}
	HostConfig struct {
		Mounts []struct {
			Type, Target  string
			VolumeOptions VolumeOptions
		}
	}
	State struct {
		ExitCode  int
		Status    string
		StartedAt string
		Health    *struct{ Status string }
	}
	Mounts []struct {
		Type, Source, Destination, Name string
		RW                              bool
	}
}

var containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

type Image struct {
	ID, Os, Architecture, Variant string
	RepoDigests                   []string
	Config                        struct{ Volumes map[string]struct{} }
}

type Stat struct{ ID, CPUPerc, MemUsage, MemPerc string }

func (i Instance) Label() string { return fmt.Sprintf("%s #%d", i.Service, i.Index) }

func (i Instance) Ready() bool {
	return i.Status == "running" && (i.Health == "" || i.Health == "healthy")
}

func (c Client) Instances(ctx context.Context, d config.Deployment) ([]Instance, error) {
	raw, err := c.compose(ctx, d, nil, "ps", "--all", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("Docker unavailable · %w", err)
	}
	ps, err := rows[struct{ ID string }](raw)
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, nil
	}
	ids := []string{"container", "inspect"}
	for _, p := range ps {
		if !containerID.MatchString(p.ID) {
			return nil, errors.New("invalid Compose container ID")
		}
		ids = append(ids, p.ID)
	}
	raw, err = c.invoke(ctx, "", nil, "container inspection", ids...)
	if err != nil {
		return nil, err
	}
	var list []inspected
	if json.Unmarshal(raw, &list) != nil || len(list) != len(ps) {
		return nil, errors.New("invalid Docker inspection response")
	}
	out := make([]Instance, 0, len(ps))
	for n, item := range list {
		labels := item.Config.Labels
		const prefix = "com.docker.compose."
		if labels[prefix+"project"] != d.Project || !containerID.MatchString(item.ID) || !strings.HasPrefix(item.ID, ps[n].ID) {
			return nil, errors.New("unexpected container identity")
		}
		if strings.EqualFold(labels[prefix+"oneoff"], "true") {
			continue
		}
		svc := labels[prefix+"service"]
		idx, _ := strconv.Atoi(labels[prefix+"container-number"])
		if svc == "" || idx < 1 {
			return nil, errors.New("missing Compose service or replica label")
		}
		i := Instance{ID: item.ID, Service: svc, Index: idx, ImageID: item.Image, Ref: item.Config.Image, Status: item.State.Status, ConfigHash: labels[prefix+"config-hash"]}
		i.ExitCode = item.State.ExitCode
		i.CreatedAt, _ = time.Parse(time.RFC3339Nano, item.Created)
		i.StartedAt, _ = time.Parse(time.RFC3339Nano, item.State.StartedAt)
		if item.State.Health != nil {
			i.Health = item.State.Health.Status
		}
		// Docker exposes the volume name in Mounts and its subpath in
		// HostConfig.Mounts. The same volume can serve several destinations.
		options := map[string]VolumeOptions{}
		for _, spec := range item.HostConfig.Mounts {
			if spec.Type == "volume" {
				options[spec.Target] = spec.VolumeOptions
			}
		}
		for _, v := range item.Mounts {
			mount := Mount{Type: v.Type, Source: v.Source, Target: v.Destination, ReadOnly: !v.RW}
			if v.Type == "volume" {
				mount.Source = v.Name
				mount.Volume = options[v.Destination]
				_, declared := item.Config.Volumes[v.Destination]
				mount.Anonymous = c.anonymousVolume(ctx, v.Name)
				mount.FromImage = declared && mount.Anonymous
			}
			i.Mounts = append(i.Mounts, mount)
		}
		slices.SortFunc(i.Mounts, func(a, b Mount) int { return strings.Compare(a.Target, b.Target) })
		out = append(out, i)
	}
	slices.SortFunc(out, func(a, b Instance) int {
		if a.Service == b.Service {
			return a.Index - b.Index
		}
		return strings.Compare(a.Service, b.Service)
	})
	return out, nil
}

func (i Image) Platform() string {
	if i.Os == "" || i.Architecture == "" {
		return ""
	}
	p := i.Os + "/" + i.Architecture
	if i.Variant != "" {
		p += "/" + i.Variant
	}
	return p
}

func (i Image) Digest(repository string) string {
	var found string
	for _, ref := range i.RepoDigests {
		d, err := name.NewDigest(ref)
		if err != nil || d.Context().Name() != repository {
			continue
		}
		if found != "" && found != d.Identifier() {
			return ""
		}
		found = d.Identifier()
	}
	return found
}

func (c Client) Image(ctx context.Context, ref string) (Image, error) {
	b, err := c.invoke(ctx, "", nil, "image inspection", "image", "inspect", ref)
	if err != nil {
		return Image{}, err
	}
	var list []Image
	if json.Unmarshal(b, &list) != nil || len(list) != 1 || list[0].ID == "" {
		return Image{}, errors.New("invalid local image identity")
	}
	return list[0], nil
}

func (c Client) Stats(ctx context.Context, instances []Instance) ([]Stat, error) {
	a := []string{"stats", "--no-stream", "--no-trunc", "--format", "json"}
	flags := len(a)
	for _, i := range instances {
		if i.Status == "running" {
			a = append(a, i.ID)
		}
	}
	if len(a) == flags {
		return nil, nil
	}
	b, err := c.invoke(ctx, "", nil, "Docker stats", a...)
	if err != nil {
		return nil, err
	}
	return rows[Stat](b)
}

// Private

// Compose reattaches an image volume by name on recreation. Require
// Docker's anonymous-volume label before treating it as implicit storage.
func (c Client) anonymousVolume(ctx context.Context, name string) bool {
	if len(name) != 64 || !containerID.MatchString(name) {
		return false
	}
	data, err := c.invoke(ctx, "", nil, "volume inspection", "volume", "inspect", "--format", "{{json .Labels}}", name)
	var labels map[string]string
	if err != nil || json.Unmarshal(data, &labels) != nil {
		return false
	}
	_, anonymous := labels["com.docker.volume.anonymous"]
	return anonymous
}
