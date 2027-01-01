package registry

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"golang.org/x/mod/semver"
)

const (
	historyBudget = 25
	day           = 24 * time.Hour
)

var commitTag = regexp.MustCompile(`(?i)^(sha-)?[0-9a-f]{7,64}$`)

// Scan starts with the display data and work for one visit to the picker.
// The UI owns these maps. Workers only update the shared listing history.
type Scan struct {
	Images  map[string]Metadata
	Pending map[string]bool
	Checked map[string]bool
	history *tagHistory
}

// One complete listing owns one check budget, including when a user
// returns from a preview within the list's one-minute lifetime.
type tagHistory struct {
	mu               sync.Mutex
	path             string
	index            tagIndex
	keys             map[string]string
	groups           map[string]map[string]bool
	pending, checked map[string]bool
	due              []string
	dirty            int
}

// Uncached schedules every listed tag when no snapshot is available.
func Uncached(tags []string) Scan {
	s := Scan{Images: map[string]Metadata{}, Pending: map[string]bool{}, Checked: map[string]bool{}}
	for _, tag := range tags {
		s.Pending[tag] = true
	}
	return s
}

func (c *Client) Snapshot(ctx context.Context, repository, platform string, active ...string) Scan {
	c.mu.Lock()
	list := c.cache[repository]
	inMemory := maps.Clone(list.images)
	c.mu.Unlock()
	h := list.history
	if h == nil || list.until.IsZero() {
		return Scan{}
	}
	s, idx := h.plan(active)
	dates := make(map[string]time.Time)
	missing := make(map[string]string)
	scheduled := make(map[string]bool)
	for _, tag := range list.tags {
		if ctx.Err() != nil {
			break
		}
		record := idx.Tags[h.keys[tag]]
		if record.Digest == "" {
			continue
		}
		image := inMemory[imageKey{tag, platform}]
		if s.Pending[tag] || image.Digest == record.Digest {
			scheduled[record.Digest] = true
		}
		if image.Digest != record.Digest {
			date, found := dates[record.Digest]
			if !found {
				digest, _ := v1.NewHash(record.Digest)
				date, found = c.loadDate(repository, platform, digest)
				if !found {
					missing[record.Digest] = tag
				}
				dates[record.Digest] = date
			}
			image = Metadata{Digest: record.Digest, Created: date}
		}
		s.Images[tag] = image
	}
	// Date lookups belong to this platform only. Adding them to the shared
	// tag checks could leave a verified tag pending on another platform.
	for digest, tag := range missing {
		if !scheduled[digest] {
			s.Pending[tag] = true
			delete(s.Checked, tag)
		}
	}
	context.AfterFunc(ctx, h.flush)
	return s
}

// Record returns any aliases that must now be checked because membership
// changed. Throttling and cancellation leave the work pending.
func (s Scan) Record(tag string, image Metadata, err error) []string {
	h := s.history
	if h == nil || errors.Is(err, ErrRateLimit) || errors.Is(err, context.Canceled) {
		return nil
	}
	h.mu.Lock()
	key, ok := h.keys[tag]
	if !ok {
		h.mu.Unlock()
		return nil
	}
	old := h.index.Tags[key]
	// A date-only lookup needn't rewrite the entire repository index
	// or advance the tag's stability schedule. Still reconcile moves.
	if !h.pending[tag] && err == nil && old.Digest != "" && old.Digest == image.Digest {
		h.checked[tag] = true
		h.mu.Unlock()
		return nil
	}
	delete(h.pending, tag)
	var more []string
	if err != nil || image.Digest == "" {
		h.checked[tag] = false
		old.Recheck = true
		h.index.Tags[key] = old
	} else {
		h.checked[tag] = true
		next := tagRecord{Digest: image.Digest, Checked: time.Now().UTC()}
		if old.Digest == image.Digest {
			next.Moved = old.Moved
			next.Unchanged = min(3, old.Unchanged+1)
		} else {
			if old.Digest != "" {
				next.Moved = next.Checked
				delete(h.groups[old.Digest], tag)
				more = h.queueGroup(old.Digest)
			}
			more = append(more, h.queueGroup(image.Digest)...)
			h.add(tag, image.Digest)
		}
		h.index.Tags[key] = next
	}
	h.dirty++
	flush := h.dirty >= 32 || len(h.pending) == 0
	h.mu.Unlock()
	if flush {
		h.flush()
	}
	return more
}

// Private

func (h *tagHistory) plan(active []string) (Scan, tagIndex) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, tag := range active {
		if key, ok := h.keys[tag]; ok {
			h.queueGroup(h.index.Tags[key].Digest)
		}
	}
	// Reserve the historical budget only after active groups are known.
	budget := historyBudget
	for _, tag := range h.due {
		if !h.pending[tag] {
			h.pending[tag] = true
			budget--
			if budget == 0 {
				break
			}
		}
	}
	h.due = nil
	return Scan{
		Images:  make(map[string]Metadata, len(h.keys)),
		Pending: maps.Clone(h.pending),
		Checked: maps.Clone(h.checked),
		history: h,
	}, h.index.snapshot()
}

// A live preview or confirmation found a move. The next picker must
// refresh both groups, even if the one-minute listing is still valid.
func (h *tagHistory) invalidateMove(tag, digest string) bool {
	h.mu.Lock()
	key := h.keys[tag]
	old := h.index.Tags[key]
	if old.Digest == "" || old.Digest == digest {
		h.mu.Unlock()
		return false
	}
	for _, group := range []string{old.Digest, digest} {
		for member := range h.groups[group] {
			k := h.keys[member]
			r := h.index.Tags[k]
			r.Recheck = true
			h.index.Tags[k] = r
		}
	}
	now := time.Now().UTC()
	h.index.Tags[key] = tagRecord{Digest: digest, Checked: now, Moved: now, Recheck: true}
	h.dirty++
	h.mu.Unlock()
	h.flush()
	return true
}

func (h *tagHistory) add(tag, digest string) {
	if h.groups[digest] == nil {
		h.groups[digest] = map[string]bool{}
	}
	h.groups[digest][tag] = true
}

func (h *tagHistory) queueGroup(digest string) []string {
	var added []string
	for tag := range h.groups[digest] {
		if _, done := h.checked[tag]; done {
			continue
		}
		// If the picker closes during reconciliation, remember the work.
		key := h.keys[tag]
		record := h.index.Tags[key]
		record.Recheck = true
		h.index.Tags[key] = record
		if !h.pending[tag] {
			h.pending[tag] = true
			added = append(added, tag)
		}
	}
	return added
}

func (h *tagHistory) flush() {
	h.mu.Lock()
	if h.dirty == 0 || h.path == "" {
		h.mu.Unlock()
		return
	}
	idx := h.index.snapshot()
	h.dirty = 0
	h.mu.Unlock()
	idx.save(h.path)
}

// Helpers

func newHistory(path string, tags []string, listed time.Time, force bool, previous *tagHistory) *tagHistory {
	prev := readIndex(path)
	if previous != nil && previous.path == path {
		previous.mu.Lock()
		memory := previous.index.snapshot()
		previous.mu.Unlock()
		prev = memory.merge(prev)
	}
	h := &tagHistory{
		path:    path,
		index:   tagIndex{Version: 1, Listed: listed, Tags: make(map[string]tagRecord, len(tags))},
		keys:    make(map[string]string, len(tags)),
		groups:  map[string]map[string]bool{},
		pending: map[string]bool{},
		checked: map[string]bool{},
	}
	for _, tag := range tags {
		key := tagKey(tag)
		h.keys[tag] = key
		r := prev.Tags[key]
		if !validRecord(r, listed) {
			r = tagRecord{}
		}
		h.index.Tags[key] = r
		if r.Digest != "" {
			h.add(tag, r.Digest)
		}
	}
	for key, old := range prev.Tags {
		if _, exists := h.index.Tags[key]; !exists {
			h.queueGroup(old.Digest)
			h.dirty++
		}
	}
	type dueTag struct {
		tag      string
		deadline time.Time
	}
	var due []dueTag
	for _, tag := range tags {
		r := h.index.Tags[h.keys[tag]]
		switch {
		case force || r.Digest == "":
			h.pending[tag] = true
		case floating(tag) || (!r.Moved.IsZero() && listed.Sub(r.Moved) < 30*day):
			h.queueGroup(r.Digest)
		case r.Recheck:
			h.pending[tag] = true
		default:
			if deadline := nextCheck(tag, r); !deadline.After(listed) {
				due = append(due, dueTag{tag, deadline})
			}
		}
	}
	slices.SortStableFunc(due, func(a, b dueTag) int { return a.deadline.Compare(b.deadline) })
	for _, item := range due {
		h.due = append(h.due, item.tag)
	}
	h.flush()
	return h
}

func floating(tag string) bool {
	switch strings.ToLower(tag) {
	case "latest", "main", "master", "stable", "staging", "production", "prod", "dev", "nightly", "edge":
		return true
	}
	if commitTag.MatchString(tag) {
		return false
	}
	ver := normalized(tag)
	return semver.IsValid(ver) && semver.Canonical(ver) != ver
}

func nextCheck(tag string, r tagRecord) time.Time {
	level := r.Unchanged
	if !semver.IsValid(normalized(tag)) && !commitTag.MatchString(tag) {
		level--
	}
	interval := []time.Duration{time.Hour, day, 7 * day, 30 * day}[min(3, level+1)]
	// Stable jitter keeps a cold scan from expiring all at once.
	sum := sha256.Sum256([]byte(tag))
	return r.Checked.Add(interval - time.Duration(binary.BigEndian.Uint64(sum[:8])%uint64(interval/5)))
}
