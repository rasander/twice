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
	Tags(context.Context, string, bool) ([]string, error)
	Describe(ctx context.Context, repository, tag, platform string) (Metadata, error)
	Resolve(ctx context.Context, repository, tag string) (string, error)
}

type Metadata struct {
	Digest  string
	Created time.Time
}

type imageKey struct {
	tag, platform string
}

type Client struct {
	Keychain  authn.Keychain
	transport http.RoundTripper
	mu        sync.Mutex
	cache     map[string]cached
}

type cached struct {
	tags   []string
	until  time.Time
	images map[imageKey]Metadata
}

var validTag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

func (c *Client) Tags(ctx context.Context, repository string, refresh bool) ([]string, error) {
	c.mu.Lock()
	v := c.cache[repository]
	c.mu.Unlock()
	if !refresh && time.Now().Before(v.until) {
		return slices.Clone(v.tags), nil
	}
	repo, err := name.NewRepository(repository)
	if err != nil {
		return nil, errors.New("invalid registry repository")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	raw, err := remote.List(repo, c.options(ctx)...)
	if err != nil {
		return nil, explain(ctx, err)
	}
	tags := sortTags(raw)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[repository] = cached{
		tags:   slices.Clone(tags),
		until:  time.Now().Add(time.Minute),
		images: make(map[imageKey]Metadata),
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
	desc, err := c.descriptor(ctx, repository, tag, remote.WithPlatform(*target))
	if err != nil {
		return Metadata{}, err
	}
	// Keep the tag's top-level digest even when the date comes from a child image.
	image := Metadata{Digest: desc.Digest.String(), Created: imageCreated(desc)}
	if list.images != nil && ctx.Err() == nil {
		c.mu.Lock()
		list.images[key] = image
		c.mu.Unlock()
	}
	return image, nil
}

func (c *Client) Resolve(ctx context.Context, repository, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	desc, err := c.descriptor(ctx, repository, tag)
	if err != nil {
		return "", err
	}
	return desc.Digest.String(), nil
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

func (c *Client) descriptor(ctx context.Context, repository, tag string, extra ...remote.Option) (*remote.Descriptor, error) {
	if !validTag.MatchString(tag) {
		return nil, errors.New("invalid registry tag")
	}
	ref, err := name.NewTag(repository + ":" + tag)
	if err != nil {
		return nil, errors.New("invalid image reference")
	}
	desc, err := remote.Get(ref, append(c.options(ctx), extra...)...)
	if err != nil {
		return nil, explain(ctx, err)
	}
	if desc.Digest.Algorithm != "sha256" {
		return nil, errors.New("unsupported registry digest")
	}
	return desc, nil
}

func (c *Client) options(ctx context.Context) []remote.Option {
	keys := c.Keychain
	if keys == nil {
		keys = authn.DefaultKeychain
	}
	opts := []remote.Option{remote.WithAuthFromKeychain(keys), remote.WithContext(ctx), remote.WithPageSize(200)}
	if c.transport != nil {
		opts = append(opts, remote.WithTransport(c.transport))
	}
	return opts
}

// Helpers

// Use the platform image's configuration, as Docker does. Registry
// annotations can instead reflect when the index was republished.
func imageCreated(desc *remote.Descriptor) time.Time {
	image, err := desc.Image()
	if err != nil {
		return time.Time{}
	}
	config, err := image.ConfigFile()
	if err != nil {
		return time.Time{}
	}
	return config.Created.Time
}

func explain(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e, ok := errors.AsType[*transport.Error](err); ok {
		switch e.StatusCode {
		case 401, 403:
			return errors.New("registry denied access · check docker login and pull permissions")
		case 404:
			return errors.New("repository or release not found")
		case 429:
			return errors.New("registry rate limit · retry later")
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
