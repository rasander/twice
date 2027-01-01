package registry

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// LookupLimits applies to the whole registry, including other repositories
// opened while a Retry-After delay is in effect.
type LookupLimits struct {
	Parallel int
	RetryAt  time.Time
}

type registryHost struct {
	base               http.RoundTripper
	mu                 sync.Mutex
	limits             LookupLimits
	maximum, successes int
	backoff            time.Duration
}

func (c *Client) Limits(repository string) LookupLimits {
	h := c.host(repository)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.limits
}

func (h *registryHost) RoundTrip(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	paused := time.Now().Before(h.limits.RetryAt)
	h.mu.Unlock()
	if paused {
		return nil, ErrRateLimit
	}
	resp, err := h.base.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests {
		h.throttle(time.Now(), resp.Header.Get("Retry-After"))
	}
	return resp, err
}

// Private

func (c *Client) host(repository string) *registryHost {
	repo, _ := name.NewRepository(repository)
	host := repo.RegistryStr()
	parallel := 6
	if host == name.DefaultRegistry || host == "registry-1.docker.io" {
		host = name.DefaultRegistry
		parallel = 3
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := c.hosts[host]; h != nil {
		return h
	}
	if c.hosts == nil {
		c.hosts = make(map[string]*registryHost)
	}
	h := &registryHost{base: c.transport, maximum: parallel, limits: LookupLimits{Parallel: parallel}}
	if h.base == nil {
		h.base = remote.DefaultTransport
	}
	c.hosts[host] = h
	return h
}

func (h *registryHost) throttle(now time.Time, header string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Several concurrent requests can receive a 429 for the same burst.
	// Reduce concurrency once, honoring the longest requested delay.
	if !now.Before(h.limits.RetryAt) {
		h.limits.Parallel = max(1, h.limits.Parallel/2)
		h.successes = 0
		h.backoff = min(5*time.Minute, max(5*time.Second, 2*h.backoff))
	}
	until := now.Add(h.backoff)
	if seconds, err := strconv.ParseUint(strings.TrimSpace(header), 10, 32); err == nil && seconds > 0 {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if date, err := http.ParseTime(header); err == nil && date.After(now) {
		until = date
	}
	if until.After(h.limits.RetryAt) {
		h.limits.RetryAt = until
	}
}

func (h *registryHost) success() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.limits.Parallel == h.maximum || time.Now().Before(h.limits.RetryAt) {
		return
	}
	h.limits.RetryAt = time.Time{}
	h.successes++
	if h.successes >= 2*h.limits.Parallel {
		h.limits.Parallel++
		h.successes = 0
		h.backoff = 0
	}
}
