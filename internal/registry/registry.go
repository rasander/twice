// Package registry discovers images using the signed-in Docker user's keychain.
package registry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"golang.org/x/mod/semver"
)

type Registry interface {
	Limits(repository string) LookupLimits
	Tags(context.Context, string, bool) ([]string, error)
	Snapshot(context.Context, string, string, ...string) Scan
	Describe(ctx context.Context, repository, tag, platform string) (Metadata, error)
	Resolve(ctx context.Context, repository, tag string) (string, error)
}

type Metadata struct {
	Digest  string
	Created time.Time
}

type imageKey struct {
	ref, platform string
}

type Client struct {
	Keychain  authn.Keychain
	CacheDir  string
	transport http.RoundTripper
	mu        sync.Mutex
	cache     map[string]cached
	hosts     map[string]*registryHost
}

type cached struct {
	tags    []string
	until   time.Time
	images  map[imageKey]Metadata
	dates   map[imageKey]func() (time.Time, error)
	puller  *remote.Puller
	warm    bool
	history *tagHistory
}

var (
	validTag     = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	ErrRateLimit = errors.New("registry rate limit · retry later")
	ErrAccess    = errors.New("registry denied access · check docker login and pull permissions")
)

func (c *Client) Tags(ctx context.Context, repository string, refresh bool) ([]string, error) {
	c.mu.Lock()
	v := c.cache[repository]
	reuse := !refresh && time.Now().Before(v.until)
	if !reuse && v.history != nil {
		// Hide the old listing until every page succeeds. Retain observations
		// across failed relists even if the optional disk cache was busy.
		c.cache[repository] = cached{history: v.history}
	}
	c.mu.Unlock()
	if reuse {
		return slices.Clone(v.tags), nil
	}
	repo, err := name.NewRepository(repository)
	if err != nil {
		return nil, errors.New("invalid registry repository")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	puller, err := remote.NewPuller(c.options(ctx, repository)...)
	if err != nil {
		return nil, explain(ctx, err)
	}
	listed := time.Now().UTC()
	raw, err := puller.List(ctx, repo)
	if err != nil {
		return nil, explain(ctx, err)
	}
	tags := sortTags(raw)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	warm := c.hasDates(repository)
	history := newHistory(c.indexPath(repository), tags, listed, refresh, v.history)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[repository] = cached{
		tags:    slices.Clone(tags),
		until:   time.Now().Add(time.Minute),
		images:  make(map[imageKey]Metadata),
		dates:   make(map[imageKey]func() (time.Time, error)),
		puller:  puller,
		warm:    warm,
		history: history,
	}
	c.mu.Unlock()
	return tags, nil
}

// Describe shares the tag list's lifetime. Deployment checks always use Resolve.
func (c *Client) Describe(ctx context.Context, repository, tag, platform string) (Metadata, error) {
	key := imageKey{tag, platform}
	c.mu.Lock()
	list := c.cache[repository]
	cachedImage, ok := list.images[key]
	c.mu.Unlock()
	if ok && time.Now().Before(list.until) {
		return cachedImage, nil
	}

	target, err := v1.ParsePlatform(platform)
	if err != nil {
		return Metadata{}, errors.New("invalid image platform")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ref, err := tagReference(repository, tag)
	if err != nil {
		return Metadata{}, err
	}
	if list.warm {
		// HEAD checks the current digest without downloading the manifest.
		// A registry may omit the digest or not implement HEAD, so fall
		// back to the usual GET when a cache hit can't be established.
		head, err := list.puller.Head(ctx, ref)
		if err == nil && head.Digest.Algorithm == "sha256" {
			if date, found := c.loadDate(repository, platform, head.Digest); found {
				image := Metadata{Digest: head.Digest.String(), Created: date}
				c.remember(list, key, image)
				c.host(repository).success()
				return image, nil
			}
		} else if err != nil {
			if reason := explain(ctx, err); ctx.Err() != nil || reason == ErrRateLimit || reason == ErrAccess {
				return Metadata{}, reason
			}
		}
	}
	options := []remote.Option{remote.WithPlatform(*target)}
	if list.puller != nil {
		options = append(options, remote.Reuse(list.puller))
	}
	desc, err := c.descriptor(ctx, repository, ref, options...)
	if err != nil {
		return Metadata{}, err
	}
	// Keep the tag's top-level digest even when the date comes from a child image.
	image := Metadata{Digest: desc.Digest.String()}
	image.Created, err = c.creationTime(list, repository, platform, desc)
	if err != nil {
		// Missing platform metadata is optional. Surface errors that should
		// stop the rest of the scan, including those from a config blob.
		reason := explain(ctx, err)
		if ctx.Err() != nil || reason == ErrRateLimit || reason == ErrAccess {
			return image, reason
		}
	}
	if ctx.Err() == nil {
		c.remember(list, key, image)
		c.host(repository).success()
	}
	return image, nil
}

func (c *Client) Resolve(ctx context.Context, repository, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ref, err := tagReference(repository, tag)
	if err != nil {
		return "", err
	}
	desc, err := c.descriptor(ctx, repository, ref)
	if err != nil {
		return "", err
	}
	digest := desc.Digest.String()
	c.mu.Lock()
	h := c.cache[repository].history
	c.mu.Unlock()
	if h != nil && h.invalidateMove(tag, digest) {
		c.mu.Lock()
		if c.cache[repository].history == h {
			c.cache[repository] = cached{history: h}
		}
		c.mu.Unlock()
	}
	return digest, nil
}

func Group(tag string) string {
	ver := normalized(tag)
	if !semver.IsValid(ver) {
		return "other"
	}
	if semver.Prerelease(ver) != "" {
		return "prerelease"
	}
	return "stable"
}

// Private

func (c *Client) remember(list cached, key imageKey, image Metadata) {
	if list.images != nil {
		c.mu.Lock()
		list.images[key] = image
		c.mu.Unlock()
	}
}

// Aliases share a platform configuration. Fetch it once per list, even
// when concurrent lookups discover the same digest.
func (c *Client) creationTime(list cached, repository, platform string, desc *remote.Descriptor) (time.Time, error) {
	digestKey := imageKey{desc.Digest.String(), platform}
	c.mu.Lock()
	created := list.dates[digestKey]
	if created == nil {
		created = sync.OnceValues(func() (time.Time, error) {
			if date, found := c.loadDate(repository, platform, desc.Digest); found {
				return date, nil
			}
			date, err := imageCreated(desc)
			if err == nil {
				c.saveDate(repository, platform, desc.Digest, date)
			}
			return date, err
		})
		if list.dates != nil {
			list.dates[digestKey] = created
		}
	}
	c.mu.Unlock()
	date, err := created()
	if err != nil {
		c.mu.Lock()
		delete(list.dates, digestKey)
		c.mu.Unlock()
	}
	return date, err
}

func (c *Client) descriptor(ctx context.Context, repository string, ref name.Tag, extra ...remote.Option) (*remote.Descriptor, error) {
	desc, err := remote.Get(ref, append(c.options(ctx, repository), extra...)...)
	if err != nil {
		return nil, explain(ctx, err)
	}
	if desc.Digest.Algorithm != "sha256" {
		return nil, errors.New("unsupported registry digest")
	}
	return desc, nil
}

func (c *Client) options(ctx context.Context, repository string) []remote.Option {
	keys := c.Keychain
	if keys == nil {
		keys = authn.DefaultKeychain
	}
	host := c.host(repository)
	return []remote.Option{
		remote.WithAuthFromKeychain(keys), remote.WithContext(ctx), remote.WithPageSize(200),
		remote.WithTransport(host), remote.WithJobs(host.maximum),
		// The picker handles 429 once for the whole registry. Keep the
		// library's normal retries for other transient server errors.
		remote.WithRetryStatusCodes(408, 500, 502, 503, 504, 499, 522),
	}
}

// Helpers

func tagReference(repository, tag string) (name.Tag, error) {
	if !validTag.MatchString(tag) {
		return name.Tag{}, errors.New("invalid registry tag")
	}
	ref, err := name.NewTag(repository + ":" + tag)
	if err != nil {
		return name.Tag{}, errors.New("invalid image reference")
	}
	return ref, nil
}

// Use the platform image's configuration, as Docker does. Registry
// annotations can instead reflect when the index was republished.
func imageCreated(desc *remote.Descriptor) (time.Time, error) {
	image, err := desc.Image()
	if err != nil {
		return time.Time{}, err
	}
	config, err := image.ConfigFile()
	if err != nil {
		return time.Time{}, err
	}
	return config.Created.Time, nil
}

func explain(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrRateLimit) {
		return ErrRateLimit
	}
	if e, ok := errors.AsType[*transport.Error](err); ok {
		switch e.StatusCode {
		case 401, 403:
			return ErrAccess
		case 404:
			return errors.New("repository or release not found")
		case 429:
			return ErrRateLimit
		}
		return fmt.Errorf("registry returned HTTP %d", e.StatusCode)
	}
	return errors.New("registry unavailable · check connection, TLS and Docker credentials")
}

func normalized(s string) string {
	if !strings.HasPrefix(s, "v") {
		return "v" + s
	}
	return s
}

func sortTags(raw []string) []string {
	tags := slices.DeleteFunc(raw, func(s string) bool { return !validTag.MatchString(s) })
	rank := map[string]int{"stable": 0, "prerelease": 1, "other": 2}
	slices.SortFunc(tags, func(a, b string) int {
		if d := rank[Group(a)] - rank[Group(b)]; d != 0 {
			return d
		}
		if d := semver.Compare(normalized(b), normalized(a)); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(tags)
}
