package registry

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoricalTagRequestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newTagFixture(t)
		for i := range 497 {
			f.add(fmt.Sprintf("v1.0.%d", i), i)
		}
		f.add("latest", 497)
		f.add("main", 498)
		f.add("stable", 499)
		active := []string{"v1.0.10", "v1.0.20"}

		client := f.client(t)
		first := f.scan(t, client, false, active...)
		require.Len(t, first.Pending, 500)
		f.finish(t, client, first)
		assert.Equal(t, 3, f.pages)
		assert.Equal(t, 500, f.gets)
		assert.Zero(t, f.heads)

		time.Sleep(time.Minute)
		client = f.client(t)
		warm := f.scan(t, client, false, active...)
		require.Len(t, warm.Images, 500)
		assert.ElementsMatch(t, []string{"latest", "main", "stable", "v1.0.10", "v1.0.20"}, slices.Collect(maps.Keys(warm.Pending)))
		f.finish(t, client, warm)
		assert.Equal(t, 3, f.pages)
		assert.Equal(t, 5, f.heads)
		assert.Zero(t, f.gets)
		t.Logf("500 tags, warm cache: %d listing pages + %d HEAD + %d GET", f.pages, f.heads, f.gets)

		time.Sleep(2 * day)
		overdue := f.scan(t, client, false, active...)
		require.Len(t, overdue.Pending, 30)
		f.finish(t, client, overdue)
		assert.Equal(t, 30, f.heads)
		assert.Zero(t, f.gets)
		again := f.scan(t, client, false, active...)
		assert.Empty(t, again.Pending, "reopening the same list cannot spend another budget")
		assert.Zero(t, f.pages)
		forced := f.scan(t, client, true, active...)
		require.Len(t, forced.Pending, 500)
		f.finish(t, client, forced)
		assert.Equal(t, 500, f.heads)
		assert.Zero(t, f.gets)
	})
}

func TestAliasReconciliation(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	f.add("sha-1234abc", 1)
	f.add("latest", 1)
	f.add("v2.0.0", 2)
	f.add("sha-abcd123", 2)
	f.add("v3.0.0", 3)
	client := f.client(t)
	f.finish(t, client, f.scan(t, client, false))

	f.add("latest", 2)
	client = f.client(t)
	scan := f.scan(t, client, false)
	require.Len(t, scan.Pending, 3)
	checked := f.finish(t, client, scan)
	assert.ElementsMatch(t, []string{"latest", "v1.0.0", "sha-1234abc", "v2.0.0", "sha-abcd123"}, checked)
	require.Equal(t, 5, f.heads)
	client = f.client(t)
	scan = f.scan(t, client, false)
	assert.ElementsMatch(t, []string{"latest", "v2.0.0", "sha-abcd123"}, slices.Collect(maps.Keys(scan.Pending)))
	assert.Equal(t, scan.Images["v2.0.0"].Digest, scan.Images["latest"].Digest)
	assert.NotEqual(t, scan.Images["v1.0.0"].Digest, scan.Images["latest"].Digest)
	f.finish(t, client, scan)
}

func TestDeletedAndReappearingAliases(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	f.add("sha-1234abc", 1)
	client := f.client(t)
	f.finish(t, client, f.scan(t, client, false))
	delete(f.tags, "sha-1234abc")
	client = f.client(t)
	scan := f.scan(t, client, false)
	require.NotContains(t, scan.Images, "sha-1234abc")
	assert.Equal(t, []string{"v1.0.0"}, f.finish(t, client, scan))

	f.add("sha-1234abc", 1)
	client = f.client(t)
	scan = f.scan(t, client, false)
	assert.NotContains(t, scan.Images, "sha-1234abc")
	assert.Equal(t, []string{"sha-1234abc", "v1.0.0"}, f.finish(t, client, scan))
}

func TestLivePreviewInvalidatesHistoricalGroups(t *testing.T) {
	f := newAliasFixture(t)
	client := f.client(t)
	f.finish(t, client, f.scan(t, client, false))
	client = f.client(t)
	cached := f.scan(t, client, false)
	require.Empty(t, cached.Pending)
	f.add("v1.0.0", 2)
	actual, err := client.Resolve(t.Context(), f.repo, "v1.0.0")
	require.NoError(t, err)
	assert.NotEqual(t, cached.Images["v1.0.0"].Digest, actual)
	scan := f.scan(t, client, false)
	assert.Equal(t, 1, f.pages)
	assert.ElementsMatch(t, []string{"v1.0.0", "sha-1234abc", "v2.0.0"}, f.finish(t, client, scan))
	client = f.client(t)
	assert.ElementsMatch(t, []string{"v1.0.0", "v2.0.0"}, slices.Collect(maps.Keys(f.scan(t, client, false).Pending)))
}

func TestTagDeadlines(t *testing.T) {
	now := time.Now().UTC()
	for tag, intervals := range map[string][]time.Duration{
		"v3.2.1":      {day, 7 * day, 30 * day, 30 * day},
		"sha-12de345": {day, 7 * day, 30 * day, 30 * day},
		"custom":      {time.Hour, day, 7 * day, 30 * day},
	} {
		for unchanged, interval := range intervals {
			record := tagRecord{Checked: now, Unchanged: unchanged}
			deadline := nextCheck(tag, record)
			assert.Equal(t, deadline, nextCheck(tag, record))
			assert.GreaterOrEqual(t, deadline.Sub(now), interval*4/5)
			assert.LessOrEqual(t, deadline.Sub(now), interval)
		}
	}
	for _, tag := range []string{"latest", "MAIN", "stable", "production", "staging", "v2", "2.4"} {
		assert.True(t, floating(tag), tag)
	}
	assert.False(t, floating("1.2.3"))
	assert.False(t, floating("abcdef1"))
}

func TestReadsNeverExtendExpiryAndMovedTagsCoolDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newTagFixture(t)
		f.add("v1.0.0", 1)
		client := f.client(t)
		f.finish(t, client, f.scan(t, client, false))
		path := client.indexPath(f.repo)
		record := func() tagRecord { return readIndex(path).Tags[tagKey("v1.0.0")] }
		before := record()
		require.True(t, before.Moved.IsZero())
		time.Sleep(time.Hour)
		assert.Empty(t, f.scan(t, client, false).Pending)
		assert.Equal(t, before, record())
		f.add("v1.0.0", 2)
		f.finish(t, client, f.scan(t, client, true))
		assert.Equal(t, time.Now().UTC(), record().Moved)
		assert.Zero(t, record().Unchanged)
		time.Sleep(29 * day)
		f.finish(t, client, f.scan(t, client, false))
		time.Sleep(time.Minute)
		f.finish(t, client, f.scan(t, client, false))
		assert.Equal(t, 1, f.heads)
		time.Sleep(day)
		assert.Empty(t, f.scan(t, client, false).Pending)
	})
}

func TestNewPlatformQueuesOneMemberOfAnUnchangedGroup(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	f.add("sha-1234abc", 1)
	client := f.client(t)
	f.finish(t, client, f.scan(t, client, false))
	client = f.client(t)
	_, err := client.Tags(t.Context(), f.repo, false)
	require.NoError(t, err)
	scan := client.Snapshot(t.Context(), f.repo, "linux/arm64")
	require.Len(t, scan.Images, 2)
	assert.Len(t, scan.Pending, 1)
	for _, image := range scan.Images {
		assert.True(t, image.Created.IsZero())
	}
	path := client.indexPath(f.repo)
	before := readIndex(path)
	for tag := range scan.Pending {
		image, err := client.Describe(t.Context(), f.repo, tag, "linux/arm64")
		require.NoError(t, err)
		assert.Empty(t, scan.Record(tag, image, nil))
	}
	assert.Equal(t, before, readIndex(path), "fetching a platform date should leave the tag schedule alone")
	assert.Empty(t, client.Snapshot(t.Context(), f.repo, "linux/arm64").Pending)
}

func TestPlatformDateLookupStaysLocalToThePicker(t *testing.T) {
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	client := f.client(t)
	f.finish(t, client, f.scan(t, client, false))

	// Leave without fetching the new platform's date, then return to
	// the original platform within the same listing.
	arm := client.Snapshot(t.Context(), f.repo, "linux/arm64")
	assert.True(t, arm.Pending["v1.0.0"])
	assert.Empty(t, arm.Checked)
	amd := client.Snapshot(t.Context(), f.repo, "linux/amd64")
	assert.Empty(t, amd.Pending)
	assert.True(t, amd.Checked["v1.0.0"])
	assert.False(t, amd.Images["v1.0.0"].Created.IsZero())
}

func TestIncompleteListingLeavesIndexUntouched(t *testing.T) {
	f := newTagFixture(t)
	f.add("private-test-tag", 1)
	c := f.client(t)
	f.finish(t, c, f.scan(t, c, false))
	path := c.indexPath(f.repo)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(before), "private-test-tag")
	assert.NotContains(t, string(before), f.repo)
	delete(f.tags, "private-test-tag")
	for n := range 201 {
		f.add(fmt.Sprintf("t%d", n), n)
	}
	f.pages, f.failPage = 0, 2
	_, err = c.Tags(t.Context(), f.repo, true)
	require.ErrorIs(t, err, ErrAccess)
	assert.Empty(t, c.Snapshot(t.Context(), f.repo, "linux/amd64").Images)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

type tagFixture struct {
	dir, repo          string
	tags               map[string]string
	pages, heads, gets int
	failPage           int
}

// Private

func (f *tagFixture) add(tag string, image int) {
	f.tags[tag] = manifestWithDate(time.Unix(int64(image), 0).UTC().Format(time.RFC3339))
}

func (f *tagFixture) client(t *testing.T) *Client {
	t.Helper()
	c, repo := testRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/team/app/tags/list" {
			f.pages++
			if f.pages == f.failPage {
				http.Error(w, "secret-sentinel", http.StatusForbidden)
				return
			}
			tags := slices.Sorted(maps.Keys(f.tags))
			start, _ := strconv.Atoi(r.URL.Query().Get("last"))
			end := min(len(tags), start+200)
			if end < len(tags) {
				w.Header().Set("Link", fmt.Sprintf(`</v2/team/app/tags/list?n=200&last=%d>; rel="next"`, end))
			}
			json.NewEncoder(w).Encode(map[string]any{"tags": tags[start:end]})
			return
		}
		tag := strings.TrimPrefix(r.URL.Path, "/v2/team/app/manifests/")
		manifest, ok := f.tags[tag]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest))))
		w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
		if r.Method == http.MethodHead {
			f.heads++
			return
		}
		f.gets++
		fmt.Fprint(w, manifest)
	})
	f.repo = repo
	c.CacheDir = f.dir
	return c
}

func (f *tagFixture) scan(t *testing.T, c *Client, force bool, active ...string) Scan {
	t.Helper()
	f.pages, f.heads, f.gets = 0, 0, 0
	_, err := c.Tags(t.Context(), f.repo, force)
	require.NoError(t, err)
	return c.Snapshot(t.Context(), f.repo, "linux/amd64", active...)
}

func (f *tagFixture) finish(t *testing.T, c *Client, scan Scan) []string {
	t.Helper()
	todo := slices.Sorted(maps.Keys(scan.Pending))
	var checks []string
	for len(todo) > 0 {
		tag := todo[0]
		todo = todo[1:]
		require.NotContains(t, checks, tag)
		image, err := c.Describe(t.Context(), f.repo, tag, "linux/amd64")
		require.NoError(t, err)
		todo = append(todo, scan.Record(tag, image, err)...)
		checks = append(checks, tag)
	}
	return checks
}

// Helpers

func newTagFixture(t *testing.T) *tagFixture {
	t.Helper()
	return &tagFixture{dir: t.TempDir(), tags: map[string]string{}}
}

func newAliasFixture(t *testing.T) *tagFixture {
	t.Helper()
	f := newTagFixture(t)
	f.add("v1.0.0", 1)
	f.add("sha-1234abc", 1)
	f.add("v2.0.0", 2)
	f.add("v3.0.0", 3)
	return f
}
