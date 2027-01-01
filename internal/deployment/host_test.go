package deployment

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/rasander/twice/internal/compose"
	"github.com/rasander/twice/internal/config"
)

func TestHostInventoryUsesComposeOwnership(t *testing.T) {
	catalog := config.Catalog{Deployments: []config.Deployment{
		{Project: "shop"},
		{Project: "broken", Issue: "invalid deployment"},
	}}
	snapshot := compose.HostSnapshot{Containers: []compose.Container{
		{Project: "shop", Service: "web", State: "running", Status: "Up 1h (unhealthy)"},
		{Project: "shop", Service: "web", State: "running", Status: "Up 1h (healthy)"},
		{Project: "shop", Service: "redis", State: "exited"},
		{Project: "shop", Service: "web", OneOff: "True", State: "exited"},
		{Name: "shop-web-1", State: "running"},
		{Project: "shop-old", Service: "web", State: "restarting"},
		{Project: "shop", State: "paused"},
		{Project: "broken", Service: "web", State: "created"},
	}}
	h := hostInventory(snapshot, catalog)
	assert.Len(t, h.Containers, 8)
	assert.Equal(t, snapshot.Containers[3:], h.Unmanaged)
	assert.Equal(t, 3, h.Running)
	assert.Equal(t, 3, h.Stopped)
	assert.Equal(t, 1, h.Unhealthy)
	assert.Equal(t, 1, h.Restarting)
	assert.Equal(t, 1, h.Paused)
	assert.Equal(t, snapshot.Containers, hostInventory(snapshot, config.Catalog{}).Unmanaged)
}
