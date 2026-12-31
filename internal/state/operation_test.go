package state

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecentOperations(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)
	recent := func(id string) []Attempt {
		t.Helper()
		entries, err := s.Recent("test", id)
		require.NoError(t, err)
		return entries
	}
	assert.Empty(t, recent("app/test"))
	_, err := s.Recent("../test", "app/test")
	require.Error(t, err)
	for n := range 23 {
		a := Attempt{Project: "test", Deployment: "app/test", Action: "Restart", Result: "verified", Started: time.Unix(int64(n), 0).UTC()}
		require.NoError(t, s.Begin(a))
		require.NoError(t, s.Finish(a))
	}
	assert.Empty(t, recent("different/test"))
	// A concurrent writer may not have finished its final line.
	f, err := os.OpenFile(s.history("test"), os.O_WRONLY|os.O_APPEND, 0600)
	require.NoError(t, err)
	_, err = f.WriteString(`{"project":"test"`)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	entries := recent("app/test")
	require.Len(t, entries, 20)
	assert.EqualValues(t, 22, entries[0].Started.Unix())
	assert.EqualValues(t, 3, entries[19].Started.Unix())

	// If that writer was interrupted, the next entry must still be readable.
	next := Attempt{Project: "test", Deployment: "app/test", Action: "Deploy", Result: "verified"}
	require.NoError(t, s.Begin(next))
	require.NoError(t, s.Finish(next))
	entries = recent("app/test")
	require.Len(t, entries, 20)
	assert.Equal(t, next, entries[0])
	assert.EqualValues(t, 22, entries[1].Started.Unix())
}
