package registry

import (
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryLookupLimits(t *testing.T) {
	var client Client
	assert.Equal(t, 6, client.Limits("ghcr.io/team/shop").Parallel)
	assert.Equal(t, 6, client.Limits("registry.example/shop").Parallel)
	assert.Equal(t, 3, client.Limits("index.docker.io/library/busybox").Parallel)
	assert.Same(t, client.host("docker.io/library/busybox"), client.host("busybox"))
	assert.Same(t, client.host("index.docker.io/team/app"), client.host("registry-1.docker.io/team/other"))
}

func TestRetryAfterAppliesAcrossRepositoriesWithoutImmediateRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := 0
		c, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
			requests++
			if requests == 1 {
				w.Header().Set("Retry-After", "90")
				http.Error(w, "secret-sentinel", http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"tags":["v1"]}`)
		})
		until := time.Now().Add(90 * time.Second)
		_, err := c.Tags(t.Context(), repo, false)
		require.ErrorIs(t, err, ErrRateLimit)
		assert.NotContains(t, err.Error(), "secret-sentinel")
		assert.Equal(t, LookupLimits{Parallel: 3, RetryAt: until}, c.Limits("test.example/another/repo"))
		assert.Equal(t, 6, c.Limits("other.example/team/app").Parallel)
		time.Sleep(89 * time.Second)
		_, err = c.Tags(t.Context(), "test.example/another/repo", true)
		require.ErrorIs(t, err, ErrRateLimit)
		_, err = c.Resolve(t.Context(), repo, "v1")
		require.ErrorIs(t, err, ErrRateLimit)
		assert.Equal(t, 1, requests)
		time.Sleep(time.Second)
		tags, err := c.Tags(t.Context(), repo, true)
		require.NoError(t, err)
		assert.Equal(t, []string{"v1"}, tags)
		assert.Equal(t, 2, requests)
	})
}

func TestThrottleBackoffAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Client
		repo := "ghcr.io/team/shop"
		h := c.host(repo)
		now := time.Now()
		h.throttle(now, "invalid")
		assert.Equal(t, 5*time.Second, time.Until(c.Limits(repo).RetryAt))
		h.throttle(now, now.Add(30*time.Second).UTC().Format(http.TimeFormat))
		h.throttle(now, "12")
		assert.Equal(t, 30*time.Second, time.Until(c.Limits(repo).RetryAt))
		assert.Equal(t, 3, c.Limits(repo).Parallel)
		time.Sleep(30 * time.Second)
		h.throttle(time.Now(), "")
		assert.Equal(t, 10*time.Second, time.Until(c.Limits(repo).RetryAt))
		assert.Equal(t, 1, c.Limits(repo).Parallel)
		for range 10 {
			h.success()
		}
		assert.Equal(t, 1, c.Limits(repo).Parallel)
		time.Sleep(10 * time.Second)
		h.success()
		h.success()
		assert.Equal(t, 2, c.Limits(repo).Parallel)
		for range 100 {
			h.success()
		}
		assert.Equal(t, 6, c.Limits(repo).Parallel)
	})
}
