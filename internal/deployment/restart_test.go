package deployment

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rasander/twice/internal/compose"
)

func TestRestartNeedsANewStartTime(t *testing.T) {
	i := compose.Instance{ID: "one", Service: "web", Status: "running"}
	p := Plan{Target: Status{Instances: []compose.Instance{i}}, Services: []string{"web"}}
	_, err := verifyRestart(p, []compose.Instance{i})
	assert.ErrorContains(t, err, "could not verify restart")

	i.StartedAt = time.Now().UTC()
	ready, err := verifyRestart(p, []compose.Instance{i})
	require.NoError(t, err)
	assert.True(t, ready)
	p.Target.Instances[0] = i
	_, err = verifyRestart(p, []compose.Instance{i})
	assert.ErrorContains(t, err, "could not verify restart")
}

func TestRestartScope(t *testing.T) {
	s := Status{
		ReleaseServices: []string{"web"},
		Model:           compose.Model{Services: map[string]compose.Service{"web": {}, "db": {}, "redis": {}, "missing": {}}},
		Instances:       []compose.Instance{{Service: "web"}, {Service: "web"}, {Service: "redis"}, {Service: "db", Status: "exited"}, {Service: "orphan"}},
	}
	plan := func(request Request) Plan { return Plan{Request: request, Target: s, Services: s.ReleaseServices} }
	all := plan(Request{AllServices: true})
	require.NoError(t, all.planRestart())
	assert.Equal(t, []string{"db", "redis", "web"}, all.Services)
	helper := plan(Request{Service: "redis"})
	require.NoError(t, helper.planRestart())
	assert.Equal(t, []string{"redis"}, helper.Services)
	group := plan(Request{})
	require.NoError(t, group.planRestart())
	assert.Equal(t, []string{"web"}, group.Services)
	for _, req := range []Request{{Service: "orphan"}, {Service: "missing"}, {Service: "web", AllServices: true}, {Service: "--help"}} {
		invalid := plan(req)
		assert.Error(t, invalid.planRestart())
	}
	assert.Equal(t, []string{"web"}, s.ReleaseServices)
}
