package deployment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
	"github.com/rasander/twice/internal/deploylog"
)

type Action string

const (
	Deploy   Action = "Deploy"
	Redeploy Action = "Redeploy saved release"
	Promote  Action = "Deploy version running in staging"
	Restart  Action = "Restart"
)

type Request struct {
	Action                       Action
	Deployment                   config.Deployment
	Tag, Service, ExpectedDigest string
	AllServices                  bool
}

type Plan struct {
	Request                   Request
	Target                    Status
	Source                    *Status
	Tag, Digest               string
	Services, Mounts, Pending []string
	Dependencies, Ports       []string
	Overlay                   []byte
	Host                      string
}

func (p Plan) Image() string { return p.Target.Model.Repository + "@" + p.Digest }

func (e Engine) Preview(ctx context.Context, r Request) (Plan, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	d := r.Deployment
	if err := e.Current(d); err != nil {
		return Plan{}, err
	}
	s := e.Read(ctx, d)
	if err := s.Fresh(); err != nil {
		return Plan{}, err
	}
	p := Plan{Request: r, Target: s, Services: d.ReleaseServices, Host: e.Docker.Host}
	if r.Action == Restart {
		if err := p.planRestart(); err != nil {
			return Plan{}, err
		}
		return p, nil
	}
	if s.StateIssue != "" {
		return Plan{}, errors.New(s.StateIssue)
	}
	if s.Absent() {
		if err := p.planFirstDeploy(); err != nil {
			return Plan{}, err
		}
	} else if err := p.planUpdate(); err != nil {
		return Plan{}, err
	}
	switch r.Action {
	case Deploy:
		p.Tag = r.Tag
		e.Docker.Log.Add(deploylog.Phase, "Resolving "+s.Model.Repository+":"+r.Tag)
		digest, err := e.Registry.Resolve(ctx, s.Model.Repository, r.Tag)
		if err != nil {
			e.Docker.Log.Add(deploylog.Failure, "Registry lookup failed")
			return Plan{}, err
		}
		e.Docker.Log.Add(deploylog.Success, "Resolved "+digest)
		if r.ExpectedDigest != "" && digest != r.ExpectedDigest {
			return Plan{}, errors.New("tag moved · refresh and preview again")
		}
		p.Digest = digest
	case Redeploy:
		if s.Saved == nil {
			return Plan{}, errors.New("no verified release saved")
		}
		p.Tag, p.Digest = s.Saved.Tag, s.Saved.Digest
		e.Docker.Log.Add(deploylog.Phase, "Using saved release "+p.Image())
	case Promote:
		source, err := e.staging(ctx, s)
		if err != nil {
			return Plan{}, err
		}
		p.Source = &source
		p.Tag, p.Digest = source.Saved.Tag, source.Saved.Digest
		e.Docker.Log.Add(deploylog.Phase, "Verified "+source.ID+" · "+p.Image())
	default:
		return Plan{}, errors.New("unsupported action")
	}
	var err error
	p.Overlay, err = e.Docker.Candidate(ctx, d, s.Model, p.Image())
	if err != nil {
		return Plan{}, err
	}
	if !s.Absent() {
		p.Pending = e.Docker.Pending(ctx, d, s.Instances)
	}
	if ctx.Err() != nil {
		return Plan{}, ctx.Err()
	}
	return p, nil
}

func (s Status) CanPromote(source Status) error {
	if source.ID == "" {
		return errors.New("no matching staging deployment")
	}
	if !source.Verified || source.Saved == nil || source.Platform == "" || source.Pending || source.StateIssue != "" || source.Health == "degraded" {
		return errors.New("staging must be running, healthy and match its saved digest")
	}
	if source.Model.Repository != s.Model.Repository {
		return errors.New("staging uses a different image repository")
	}
	for _, svc := range s.ReleaseServices {
		platform := s.Model.Services[svc].Platform
		if platform == "" {
			platform = s.Platform
		}
		if platform == "" && s.Absent() {
			// Compare the pulled image's platform to staging before creating containers.
			continue
		}
		if !samePlatform(platform, source.Platform) {
			return errors.New("cannot verify matching staging and target platforms")
		}
	}
	return nil
}

// Private

func (p *Plan) planRestart() error {
	services := p.Target.RestartableServices()
	switch {
	case p.Request.AllServices && p.Request.Service != "":
		return errors.New("ambiguous restart target")
	case p.Request.AllServices:
		p.Services = services
	case p.Request.Service != "":
		p.Services = []string{p.Request.Service}
	}
	if len(p.Services) == 0 {
		return errors.New("no containers to restart")
	}
	for _, name := range p.Services {
		if !slices.Contains(services, name) {
			return fmt.Errorf("%s has no configured containers to restart", name)
		}
	}
	return nil
}

func (p *Plan) planFirstDeploy() error {
	model := p.Target.Model
	services := slices.Clone(p.Services)
	for idx := 0; idx < len(services); idx++ {
		name := services[idx]
		svc := model.Services[name]
		if svc.Image == "" || svc.Replicas() < 1 {
			return fmt.Errorf("%s needs an image and at least one replica", name)
		}
		for dep, spec := range svc.Depends {
			if _, exists := model.Services[dep]; !exists && spec.Optional() {
				continue
			}
			if !slices.Contains(services, dep) {
				services = append(services, dep)
			}
		}
		for _, v := range svc.Volumes {
			source := model.Source(v)
			if source == "" {
				source = v.Type
			}
			p.Mounts = append(p.Mounts, name+" · "+source+" → "+v.Target)
		}
		for _, port := range svc.Ports {
			host := port.HostIP
			if host == "" {
				host = "all interfaces"
			}
			p.Ports = append(p.Ports, fmt.Sprintf("%s · %s:%s → %d/%s", name, host, port.Published, port.Target, port.Protocol))
		}
	}
	p.Dependencies = services[len(p.Services):]
	slices.Sort(p.Dependencies)
	slices.Sort(p.Mounts)
	slices.Sort(p.Ports)
	return nil
}

func (e Engine) staging(ctx context.Context, s Status) (Status, error) {
	app, env, _ := strings.Cut(s.ID, "/")
	if env != "production" {
		return Status{}, errors.New("select the production deployment")
	}
	catalog, err := config.Load(e.Path)
	if err != nil {
		return Status{}, err
	}
	staging, ok := catalog.Find(app + "/staging")
	if !ok {
		return Status{}, errors.New("no matching staging deployment")
	}
	source := e.Read(ctx, staging)
	return source, s.CanPromote(source)
}

func (p Plan) checkDependencies(instances []compose.Instance) error {
	for _, service := range slices.Concat(p.Services, p.Dependencies) {
		for dep, spec := range p.Target.Model.Services[service].Depends {
			if slices.Contains(p.Services, dep) || spec.Optional() && !slices.Contains(p.Dependencies, dep) {
				continue
			}
			if !allReplicas(instances, []string{dep}, spec.Ready) {
				return fmt.Errorf("required dependency %s is not ready", dep)
			}
		}
	}
	return nil
}

func (p *Plan) planUpdate() error {
	if err := p.checkDependencies(p.Target.Instances); err != nil {
		return err
	}
	counts := p.Target.Counts()
	for _, svc := range p.Services {
		if counts[svc] == 0 {
			return fmt.Errorf("%s missing · provision the service with Compose first", svc)
		}
		if err := p.checkMounts(svc); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) checkMounts(svc string) error {
	s := p.Target
	desired := map[string]compose.Mount{}
	for _, v := range s.Model.Services[svc].Volumes {
		if v.Type != "volume" && v.Type != "bind" {
			continue
		}
		v.Source = s.Model.Source(v)
		desired[v.Target] = v
		source := v.Source
		if source == "" {
			source = "anonymous"
		}
		p.Mounts = append(p.Mounts, svc+" · "+source+" → "+v.Target)
	}
	for _, i := range s.Instances {
		if i.Service != svc {
			continue
		}
		found := map[string]bool{}
		for _, mount := range i.Mounts {
			if mount.Type != "volume" && mount.Type != "bind" {
				continue
			}
			v, ok := desired[mount.Target]
			if !ok {
				// Dockerfile VOLUME and Compose configs may introduce undeclared mounts.
				p.Mounts = append(p.Mounts, svc+" · extra live mount "+mount.Target)
				continue
			}
			if mount.Type != v.Type || (v.Source != "" && v.Source != mount.Source) || v.ReadOnly != mount.ReadOnly {
				return fmt.Errorf("storage changed for %s at %s · reconcile with Compose first", svc, v.Target)
			}
			found[v.Target] = true
		}
		if len(found) != len(desired) {
			return fmt.Errorf("new or missing storage for %s · reconcile with Compose first", svc)
		}
	}
	return nil
}

// Helpers

func samePlatform(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b || (strings.HasSuffix(a, "/arm64") && b == a+"/v8") || (strings.HasSuffix(b, "/arm64") && a == b+"/v8")
}
