package deployment

import (
	"context"
	"strings"
	"time"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
)

type Host struct {
	compose.HostSnapshot
	Running, Stopped, Paused, Unhealthy, Restarting int
	Unmanaged                                       []compose.Container
}

func (e Engine) ReadHost(ctx context.Context, catalog config.Catalog) Host {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return hostInventory(e.Docker.HostStatus(ctx), catalog)
}

// Helpers

// Match exact Compose labels against the whole catalog, independent of
// filters and the timing of individual project inspections.
func hostInventory(snapshot compose.HostSnapshot, catalog config.Catalog) Host {
	projects := make(map[string]bool)
	for _, d := range catalog.Deployments {
		if d.Project != "" && d.Issue == "" {
			projects[d.Project] = true
		}
	}
	host := Host{HostSnapshot: snapshot}
	for _, c := range snapshot.Containers {
		if !projects[c.Project] || c.Service == "" || strings.EqualFold(c.OneOff, "true") {
			host.Unmanaged = append(host.Unmanaged, c)
		}
		switch c.State {
		case "running":
			host.Running++
		case "restarting":
			host.Restarting++
		case "paused":
			host.Paused++
		case "created", "exited", "dead":
			host.Stopped++
		}
		if c.Unhealthy() {
			host.Unhealthy++
		}
	}
	return host
}
