package deploylog

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBoundedSnapshot(t *testing.T) {
	log := new(Log)
	log.Add(Output, "old")
	log.Add(Command, "docker\nrestart\x1b")
	events, rev := log.Snapshot(0)
	require.Len(t, events, 2)
	assert.Equal(t, "docker restart ", events[1].Text)
	unchanged, _ := log.Snapshot(rev)
	assert.Empty(t, unchanged)
	for range 200 {
		log.Add(Output, strings.Repeat("x", 1024))
	}
	log.Add(Success, "exit 0")
	events, _ = log.Snapshot(rev)
	assert.LessOrEqual(t, len(events), 129)
	assert.Equal(t, "Earlier entries omitted", events[0].Text)
	assert.Equal(t, "exit 0", events[len(events)-1].Text)
}
