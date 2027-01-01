package registry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRegistry http.HandlerFunc

func TestDescribeImageConfig(t *testing.T) {
	config := `{"created":"2026-02-14T11:45:59+01:00","architecture":"arm64","os":"linux"}`
	configID := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q,"size":%d,"mediaType":"application/vnd.oci.image.config.v1+json"},"layers":[]}`, configID, len(config))
	requests := 0
	client, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/v2/team/app/tags/list":
			fmt.Fprint(w, `{"tags":["v1"]}`)
		case "/v2/team/app/manifests/v1":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			fmt.Fprint(w, manifest)
		case "/v2/team/app/blobs/" + configID:
			fmt.Fprint(w, config)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	_, err := client.Tags(t.Context(), repo, false)
	require.NoError(t, err)
	first, err := client.Describe(t.Context(), repo, "v1", "linux/arm64")
	require.NoError(t, err)
	assert.Equal(t, "2026-02-14T10:45:59Z", first.Created.UTC().Format(time.RFC3339))
	assert.Equal(t, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest))), first.Digest)
	require.Equal(t, 3, requests)

	manifest = manifestWithDate("2026-06-01T10:00:00Z")
	cached, err := client.Describe(t.Context(), repo, "v1", "linux/arm64")
	require.NoError(t, err)
	assert.Equal(t, first, cached)
	assert.Equal(t, 3, requests)
	fresh, err := client.Resolve(t.Context(), repo, "v1")
	require.NoError(t, err)
	assert.NotEqual(t, first.Digest, fresh)
	_, err = client.Tags(t.Context(), repo, true)
	require.NoError(t, err)
	refreshed, err := client.Describe(t.Context(), repo, "v1", "linux/arm64")
	require.NoError(t, err)
	assert.Equal(t, fresh, refreshed.Digest)
	assert.Equal(t, time.June, refreshed.Created.Month())
}

func TestDescribeMultiPlatformTag(t *testing.T) {
	objects := map[string]string{}
	child := func(arch, created string) string {
		body := manifestWithDate(created)
		id := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
		objects["/v2/team/app/manifests/"+id] = body
		return fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json",
		    "platform":{"os":"linux","architecture":%q},"digest":%q,"size":%d,
		    "annotations":{"org.opencontainers.image.created":"2026-12-01T00:00:00Z"}}`, arch, id, len(body))
	}
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[%s,%s]}`,
		child("amd64", "2025-01-01T17:20:00Z"), child("arm64", "2025-02-02T18:30:00Z"))
	client, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/team/app/tags/list" {
			fmt.Fprint(w, `{"tags":["stable"]}`)
			return
		}
		if body, ok := objects[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			fmt.Fprint(w, body)
			return
		}
		assert.Equal(t, "/v2/team/app/manifests/stable", r.URL.Path)
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		fmt.Fprint(w, index)
	})
	_, err := client.Tags(t.Context(), repo, false)
	require.NoError(t, err)
	for platform, date := range map[string]string{"linux/arm64": "2025-02-02 18:30", "linux/amd64": "2025-01-01 17:20"} {
		image, err := client.Describe(t.Context(), repo, "stable", platform)
		require.NoError(t, err)
		assert.Equal(t, date, image.Created.Format("2006-01-02 15:04"))
		assert.Equal(t, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(index))), image.Digest)
	}
}

func TestMissingCreationTimeKeepsDigest(t *testing.T) {
	client, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		fmt.Fprint(w, `{"schemaVersion":2,"manifests":[]}`)
	})
	image, err := client.Describe(t.Context(), repo, "stable", "linux/arm64")
	require.NoError(t, err)
	assert.NotEmpty(t, image.Digest)
	assert.True(t, image.Created.IsZero())
}

func TestReleasesUseFullDigestAndCreationTime(t *testing.T) {
	tags := sortTags([]string{"latest", "main", "1.5", "1.5.0", "sha-20", "v9.0.0", "v2.0.0-rc.2", "lost", "unknown"})
	newest := time.Date(2026, 9, 2, 0, 0, 2, 0, time.UTC)
	common := "sha256:0123456789abcdef"
	images := map[string]Metadata{
		"latest":      {Digest: common + "a", Created: newest},
		"main":        {Digest: common + "a"},
		"1.5":         {Digest: common + "a"},
		"1.5.0":       {Digest: common + "a"},
		"sha-20":      {Digest: common + "b", Created: newest.Add(-time.Second)},
		"v9.0.0":      {Digest: "old", Created: newest.Add(-time.Hour)},
		"v2.0.0-rc.2": {Digest: "other", Created: newest.Add(-time.Hour)},
		"lost":        {},
	}
	rows := Releases(tags, images)
	require.Len(t, rows, 6)
	assert.Equal(t, []string{"1.5.0", "1.5", "latest", "main"}, rows[0].Tags)
	assert.Equal(t, newest, rows[0].Created)
	assert.Equal(t, []string{"sha-20"}, rows[1].Tags)
	assert.Equal(t, []string{"v9.0.0"}, rows[2].Tags)
	assert.Equal(t, []string{"v2.0.0-rc.2"}, rows[3].Tags)
	assert.Equal(t, []string{"lost"}, rows[4].Tags)
	assert.Equal(t, []string{"unknown"}, rows[5].Tags)
}

func TestAliasesSharePlatformConfigAcrossConcurrentLookups(t *testing.T) {
	config := `{"created":"2026-02-14T11:45:59Z","architecture":"arm64","os":"linux"}`
	id := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
	manifest := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q,"size":%d,"mediaType":"application/vnd.oci.image.config.v1+json"},"layers":[]}`, id, len(config))
	var configs atomic.Int32
	client, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/team/app/tags/list":
			fmt.Fprint(w, `{"tags":["v1.0.0","latest","main"]}`)
		case "/v2/team/app/blobs/" + id:
			configs.Add(1)
			fmt.Fprint(w, config)
		default:
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			fmt.Fprint(w, manifest)
		}
	})
	tags, err := client.Tags(t.Context(), repo, false)
	require.NoError(t, err)
	results := make(chan Metadata, len(tags))
	for _, tag := range tags {
		go func() {
			image, err := client.Describe(t.Context(), repo, tag, "linux/arm64")
			assert.NoError(t, err)
			results <- image
		}()
	}
	for range tags {
		assert.False(t, (<-results).Created.IsZero())
	}
	assert.EqualValues(t, 1, configs.Load())
}

func TestDeniedConfigRetainsDigestAndReportsAccessFailure(t *testing.T) {
	id := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("config")))
	client, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/team/app/blobs/"+id {
			http.Error(w, "secret-sentinel", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		fmt.Fprintf(w, `{"schemaVersion":2,"config":{"digest":%q,"size":6,"mediaType":"application/vnd.oci.image.config.v1+json"},"layers":[]}`, id)
	})
	image, err := client.Describe(t.Context(), repo, "main", "linux/arm64")
	require.ErrorIs(t, err, ErrAccess)
	assert.NotEmpty(t, image.Digest)
	assert.True(t, image.Created.IsZero())
}

func TestTaggedReleases(t *testing.T) {
	var requests atomic.Int32
	r, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("last") == "" {
			w.Header().Set("Link", `</v2/team/app/tags/list?last=latest>; rel="next"`)
			fmt.Fprint(w, `{"tags":["1.9.0","1.10.0-beta.3","latest"]}`)
			return
		}
		fmt.Fprint(w, `{"tags":["v1.10.0","1.9.0","sha-123","bad/tag"]}`)
	})
	tags, err := r.Tags(t.Context(), repo, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.10.0", "1.9.0", "1.10.0-beta.3", "latest", "sha-123"}, tags)
	_, err = r.Tags(t.Context(), repo, false)
	require.NoError(t, err)
	assert.EqualValues(t, 2, requests.Load())
	_, err = r.Tags(t.Context(), repo, true)
	require.NoError(t, err)
	assert.EqualValues(t, 4, requests.Load())
}

func TestRegistryErrors(t *testing.T) {
	for code, reason := range map[int]string{401: "login", 403: "login", 404: "not found", 429: "rate limit"} {
		r, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "secret-sentinel", code) })
		_, err := r.Tags(t.Context(), repo, false)
		require.ErrorContains(t, err, reason)
		assert.NotContains(t, err.Error(), "secret-sentinel")
	}
	r, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"tags":[]}`) })
	empty, err := r.Tags(t.Context(), repo, true)
	require.NoError(t, err)
	assert.Empty(t, empty)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.Tags(ctx, repo, true)
	assert.ErrorIs(t, err, context.Canceled)
}

func (handler fakeRegistry) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	w := httptest.NewRecorder()
	if r.URL.Path == "/v2/" {
		w.WriteHeader(http.StatusOK)
	} else {
		handler(w, r)
	}
	resp := w.Result()
	resp.Request = r
	return resp, nil
}

// Helpers

func manifestWithDate(created string) string {
	config := fmt.Sprintf(`{"created":%q}`, created)
	return fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"sha256:%x","size":%d,
		"mediaType":"application/vnd.oci.image.config.v1+json","data":%q},"layers":[]}`,
		sha256.Sum256([]byte(config)), len(config), base64.StdEncoding.EncodeToString([]byte(config)))
}

func testRegistry(t *testing.T, handler http.HandlerFunc) (*Client, string) {
	t.Helper()
	return &Client{Keychain: authn.NewMultiKeychain(), transport: fakeRegistry(handler)}, "test.example/team/app"
}
