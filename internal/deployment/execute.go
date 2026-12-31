package deployment

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/deploylog"
	"github.com/rasander/twice/internal/state"
)

// Execute re-creates the preview inside the lock. A stale selection never becomes a pull.
func (e Engine) Execute(ctx context.Context, p Plan, progress func(string)) error {
	d := p.Target.Deployment
	if e.Docker.Log == nil {
		e.Docker.Log = new(deploylog.Log)
	}
	log := e.Docker.Log
	report := func(phase string) {
		log.Add(deploylog.Phase, phase)
		if progress != nil {
			progress(phase)
		}
	}
	report(string(p.Request.Action) + " · " + d.ID + " · " + strings.Join(p.Services, ", "))
	store, err := state.New(d.StateDir)
	if err != nil {
		return err
	}
	projects := []string{d.Project}
	if p.Source != nil {
		projects = append(projects, p.Source.Project)
	}
	unlock, err := store.Lock(projects...)
	if err != nil {
		return fmt.Errorf("cannot lock %s · check state_dir permissions: %w", d.Project, err)
	}
	defer unlock()
	report("Rechecking target")
	fresh, err := e.Preview(ctx, p.Request)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(fresh, p) {
		return errors.New("preview changed · review the deployment again")
	}
	if p.Request.Action != Restart {
		if err := store.CheckWritable(); err != nil {
			return fmt.Errorf("release directory unavailable: %w", err)
		}
	}
	attempt := state.Attempt{
		Deployment: d.ID,
		Project:    d.Project,
		Action:     string(p.Request.Action),
		Tag:        p.Tag,
		Digest:     p.Digest,
		Services:   p.Services,
		Started:    time.Now().UTC(),
	}
	if err := store.Begin(attempt); err != nil {
		return err
	}
	phase, err := e.perform(ctx, p, store, report)
	attempt.Result = "verified"
	if err != nil {
		attempt.Result = phase + " failed"
		if errors.Is(err, context.Canceled) {
			attempt.Result = phase + " cancelled"
		}
		log.Add(deploylog.Failure, attempt.Result+" · "+err.Error())
	} else {
		log.Add(deploylog.Success, "Verified · "+attempt.Action+" complete")
	}
	attempt.Finished = time.Now().UTC()
	attempt.Events, _ = log.Snapshot(0)
	if finishErr := store.Finish(attempt); finishErr != nil {
		err = errors.Join(err, fmt.Errorf("operation record incomplete: %w", finishErr))
	}
	return err
}

// Private

// Return the failed phase for the journal. Only a verified deploy updates the release.
func (e Engine) perform(ctx context.Context, p Plan, store *state.Store, report func(string)) (string, error) {
	d, log := p.Target.Deployment, e.Docker.Log
	if p.Request.Action == Restart {
		report("Restarting " + strings.Join(p.Services, ", "))
		return "restart", e.restart(ctx, p)
	}
	report("Pulling " + p.Tag + " by digest")
	pullCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := e.Docker.Pull(pullCtx, d, p.Overlay, p.Target.Absent()); err != nil {
		return "pull", fmt.Errorf("%w · verify docker login and digest availability", err)
	}
	image, err := e.Docker.Image(pullCtx, p.Image())
	if err != nil {
		return "pull", err
	}
	if p.Source != nil && !samePlatform(p.Source.Platform, image.Platform()) {
		return "pull", errors.New("pulled platform differs from staging")
	}
	report("Checking for changes after pull")
	if err := e.recheck(ctx, p); err != nil {
		return "recheck", err
	}
	if err := p.checkImageVolumes(image); err != nil {
		return "recheck", err
	}
	for _, svc := range p.Services {
		if platform := p.Target.Model.Services[svc].Platform; platform != "" && !samePlatform(platform, image.Platform()) {
			return "recheck", fmt.Errorf("pulled image does not match %s platform", svc)
		}
	}
	report("Applying · waiting for health checks")
	applyCtx, stop := context.WithTimeout(ctx, d.WaitTimeout+30*time.Second)
	defer stop()
	if err := e.Docker.Apply(applyCtx, d, p.Overlay, p.Target.Counts()); err != nil {
		return "apply", fmt.Errorf("%w · inspect service health and logs for partial changes", err)
	}
	report("Verifying all replicas")
	instances, err := e.Docker.Instances(applyCtx, d)
	if err != nil {
		return "verification", err
	}
	if err := verify(p, instances, image.ID); err != nil {
		return "verification", err
	}
	logReplicas(log, p.Services, instances)
	r := state.Release{Target: p.Target.Target(), Tag: p.Tag, Digest: p.Digest, VerifiedAt: time.Now().UTC()}
	if err := store.SaveVerified(r); err != nil {
		return "save", fmt.Errorf("deployed but unsaved: %w", err)
	}
	log.Add(deploylog.Success, "Saved "+p.Tag+" · "+p.Digest)
	return "", nil
}

func (e Engine) restart(ctx context.Context, p Plan) error {
	d := p.Target.Deployment
	ctx, cancel := context.WithTimeout(ctx, d.WaitTimeout)
	defer cancel()
	if err := e.Docker.Restart(ctx, d, p.Services); err != nil {
		return err
	}
	e.Docker.Log.Add(deploylog.Phase, "Verifying restarted containers and health checks")
	for {
		now, err := e.Docker.Instances(ctx, d)
		if err != nil {
			return err
		}
		ready, err := verifyRestart(p, now)
		logReplicas(e.Docker.Log, p.Services, now)
		if ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for restarted containers: %w", ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

func (e Engine) recheck(ctx context.Context, p Plan) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, s := range []*Status{&p.Target, p.Source} {
		if s == nil {
			continue
		}
		if err := e.Current(s.Deployment); err != nil {
			return err
		}
		now := e.Read(ctx, s.Deployment)
		if err := now.Fresh(); err != nil {
			return err
		}
		sourceChanged := s == p.Source && (!now.Verified || now.Pending)
		if sourceChanged || now.StateIssue != "" || now.Model.Hash != s.Model.Hash ||
			!reflect.DeepEqual(now.Instances, s.Instances) || !reflect.DeepEqual(now.Saved, s.Saved) {
			return errors.New("target or staging changed during pull · preview again")
		}
	}
	return nil
}

// Helpers

func verifyRestart(p Plan, now []compose.Instance) (bool, error) {
	ready := true
	for _, old := range p.Target.Instances {
		if !slices.Contains(p.Services, old.Service) {
			continue
		}
		idx := slices.IndexFunc(now, func(i compose.Instance) bool { return i.ID == old.ID })
		if idx < 0 {
			return false, fmt.Errorf("container replaced during restart of %s", old.Label())
		}
		i := now[idx]
		if i.ImageID != old.ImageID || i.Status != "running" || !i.StartedAt.After(old.StartedAt) {
			return false, fmt.Errorf("could not verify restart of %s", old.Label())
		}
		if i.Health == "starting" {
			ready = false
		} else if !i.Ready() {
			return false, fmt.Errorf("%s is unhealthy after restart", old.Label())
		}
	}
	return ready, nil
}

func logReplicas(log *deploylog.Log, services []string, instances []compose.Instance) {
	for _, i := range instances {
		if slices.Contains(services, i.Service) {
			log.Add(deploylog.Output, strings.TrimSpace(i.Label()+" · "+i.Status+" "+i.Health))
		}
	}
}

func verify(p Plan, after []compose.Instance, imageID string) error {
	if err := p.checkDependencies(after); err != nil {
		return err
	}
	counts := p.Target.Counts()
	for _, svc := range slices.Concat(p.Services, p.Dependencies) {
		want := counts[svc]
		if p.Target.Absent() {
			want = p.Target.Model.Services[svc].Replicas()
		}
		count := 0
		for _, i := range after {
			if i.Service != svc {
				continue
			}
			count++
			if slices.Contains(p.Services, svc) && (!i.Ready() || !matchesImage(i, imageID, p.Target.Model.Repository, p.Digest)) {
				return fmt.Errorf("%s is unhealthy or running another image", i.Label())
			}
			if err := p.verifyStorage(i); err != nil {
				return err
			}
		}
		if count != want {
			return fmt.Errorf("%s replica count changed", svc)
		}
	}
	for _, old := range p.Target.Instances {
		if !slices.Contains(p.Services, old.Service) && !slices.ContainsFunc(after, func(i compose.Instance) bool { return i.ID == old.ID }) {
			return fmt.Errorf("unexpected replacement of %s", old.Label())
		}
	}
	return nil
}
