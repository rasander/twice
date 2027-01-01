package compose

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostStatusUsesOnlyFormattedReadOnlyQueries(t *testing.T) {
	var calls int
	c := Client{Host: "unix:///test", Run: func(_ context.Context, call Invocation) ([]byte, error) {
		calls++
		assert.Empty(t, call.Input)
		assert.Empty(t, call.Dir)
		if calls == 1 {
			assert.Equal(t, []string{"--host", "unix:///test", "info", "--format", infoFormat}, call.Args)
			return []byte(`{"ServerVersion":"29.1","NCPU":4,"MemTotal":4294967296,"Images":7,"DockerRootDir":"/missing-twice-fixture"}`), nil
		}
		assert.Equal(t, []string{"--host", "unix:///test", "container", "ls", "--all", "--no-trunc", "--format", containerFormat}, call.Args)
		assert.NotContains(t, containerFormat, ".Labels")
		assert.NotContains(t, containerFormat, ".Command")
		return []byte(`{"ID":"aaaaaaaabbbb","Name":"web","State":"running","Project":"shop","Service":"web"}
{"ID":"aaaaaaaacccc","Name":"cache","State":"exited","Image":"redis","Status":"Exited (0)"}`), nil
	}}
	h := c.HostStatus(t.Context())
	assert.Equal(t, 2, calls)
	assert.Equal(t, "29.1", h.ServerVersion)
	assert.Equal(t, 4, h.NCPU)
	assert.Equal(t, 7, h.Images)
	assert.False(t, h.InventoryError)
	require.Len(t, h.Containers, 2)
	assert.Equal(t, "cache", h.Containers[0].Name)
	assert.Equal(t, "shop", h.Containers[1].Project)
	assert.Equal(t, "/", h.Disk.Path)
	assert.Positive(t, h.Disk.Total)
	assert.LessOrEqual(t, h.Disk.Available, h.Disk.Total)
}

func TestHostStatusDistinguishesFailedAndEmptyInventory(t *testing.T) {
	var data []byte
	c := Client{Host: "unix:///test", Run: func(_ context.Context, call Invocation) ([]byte, error) {
		if call.Args[2] == "info" {
			return []byte(`{"ServerVersion":"29.1"}`), nil
		}
		return data, nil
	}}
	for _, invalid := range []string{"malformed", `{"ID":"bogus"}`} {
		data = []byte(invalid)
		h := c.HostStatus(t.Context())
		assert.True(t, h.InventoryError)
		assert.Empty(t, h.Containers)
		assert.NotEmpty(t, h.ServerVersion)
	}
	data = nil
	h := c.HostStatus(t.Context())
	assert.False(t, h.InventoryError)
	assert.Empty(t, h.Containers)
	c.Run = func(_ context.Context, call Invocation) ([]byte, error) {
		assert.Equal(t, "info", call.Args[2])
		return nil, errors.New("secret-sentinel")
	}
	h = c.HostStatus(t.Context())
	assert.Empty(t, h.ServerVersion)
	assert.Equal(t, "/", h.Disk.Path)
}
