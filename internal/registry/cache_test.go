package registry

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDateCacheChecksLiveDigestsAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	var requests []string
	created := "2026-03-19T13:00:00Z"
	host := func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		config := fmt.Sprintf(`{"created":%q,"architecture":"amd64","os":"linux"}`, created)
		id := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
		manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q,"size":%d,"mediaType":"application/vnd.oci.image.config.v1+json"},"layers":[]}`, id, len(config))
		switch r.URL.Path {
		case "/v2/team/app/tags/list":
			fmt.Fprint(w, `{"tags":["main","stable"]}`)
		case "/v2/team/app/manifests/main", "/v2/team/app/manifests/stable":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
			w.Header().Set("Docker-Content-Digest", fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest))))
			if r.Method == http.MethodGet {
				fmt.Fprint(w, manifest)
			}
		case "/v2/team/app/blobs/" + id:
			fmt.Fprint(w, config)
		default:
			t.Errorf("unexpected registry request %s", r.URL)
			w.WriteHeader(404)
		}
	}
	open := func() (*Client, string) {
		t.Helper()
		c, repo := testRegistry(t, host)
		c.CacheDir = dir
		_, err := c.Tags(t.Context(), repo, false)
		require.NoError(t, err)
		requests = nil
		return c, repo
	}
	c, repo := open()
	first, err := c.Describe(t.Context(), repo, "main", "linux/amd64")
	require.NoError(t, err)
	require.Len(t, requests, 2)
	assert.Equal(t, "GET /v2/team/app/manifests/main", requests[0])
	assert.Equal(t, created, first.Created.Format(time.RFC3339))

	// A new client and a different alias still need just the live digest.
	c, repo = open()
	alias, err := c.Describe(t.Context(), repo, "stable", "linux/amd64")
	require.NoError(t, err)
	assert.Equal(t, first, alias)
	assert.Equal(t, []string{"HEAD /v2/team/app/manifests/stable"}, requests)

	// Deployments and explicit refreshes must both notice a moved tag.
	created = "2026-04-20T14:00:00Z"
	requests = nil
	fresh, err := c.Resolve(t.Context(), repo, "stable")
	require.NoError(t, err)
	assert.NotEqual(t, first.Digest, fresh)
	assert.Equal(t, []string{"GET /v2/team/app/manifests/stable"}, requests)
	_, err = c.Tags(t.Context(), repo, true)
	require.NoError(t, err)
	moved, err := c.Describe(t.Context(), repo, "stable", "linux/amd64")
	require.NoError(t, err)
	assert.Equal(t, fresh, moved.Digest)
	assert.Equal(t, created, moved.Created.Format(time.RFC3339))
}

func TestDateCacheIsolationAndPermissions(t *testing.T) {
	c := Client{CacheDir: t.TempDir()}
	digest := v1.Hash{Algorithm: "sha256", Hex: fmt.Sprintf("%x", sha256.Sum256([]byte("image")))}
	date := time.Now().UTC()
	repo, platform := "test.example/private/app", "linux/arm64"
	c.saveDate(repo, platform, digest, date)
	got, ok := c.loadDate(repo, platform, digest)
	require.True(t, ok)
	assert.Equal(t, date, got)
	_, ok = c.loadDate(repo, "linux/amd64", digest)
	assert.False(t, ok)
	_, ok = c.loadDate("other.example/team/app", platform, digest)
	assert.False(t, ok)
	path := c.datePath(repo, platform, digest)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Zero(t, info.Mode().Perm()&0077)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, date.Format(time.RFC3339Nano), string(raw))
	require.NoError(t, os.WriteFile(path, []byte("damaged"), 0600))
	_, ok = c.loadDate(repo, platform, digest)
	assert.False(t, ok)
	c.saveDate(repo, platform, digest, time.Time{})
	got, ok = c.loadDate(repo, platform, digest)
	assert.True(t, ok)
	assert.True(t, got.IsZero())
}

func TestMetadataStillWorksWithoutWritableCacheOrHeadSupport(t *testing.T) {
	const created = "2026-02-14T11:45:59Z"
	headRequests := 0
	c, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/team/app/tags/list":
			fmt.Fprint(w, `{"tags":["main"]}`)
		case r.Method == http.MethodHead:
			headRequests++
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			fmt.Fprint(w, manifestWithDate(created))
		}
	})
	bad := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(bad, []byte("read only"), 0600))
	good := t.TempDir()
	for _, dir := range []string{bad, good, good} {
		c.CacheDir = dir
		_, err := c.Tags(t.Context(), repo, true)
		require.NoError(t, err)
		meta, err := c.Describe(t.Context(), repo, "main", "linux/amd64")
		require.NoError(t, err)
		assert.Equal(t, created, meta.Created.Format(time.RFC3339))
	}
	assert.Equal(t, 1, headRequests)
}
