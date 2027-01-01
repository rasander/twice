package registry

import (
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

// Release represents one top-level manifest or index. Tags[0] is the
// preferred display name. Registries do not identify a primary tag.
type Release struct {
	Metadata
	Tags []string
}

// Releases groups the registry's ordered tag list by full digest. Unresolved
// tags stay separate, even when their timestamps are identical or missing.
func Releases(tags []string, images map[string]Metadata) []Release {
	rows := make([]Release, 0, len(tags))
	byDigest := make(map[string]int)
	for idx, tag := range tags {
		image := images[tag]
		if image.Digest != "" {
			if pos, ok := byDigest[image.Digest]; ok {
				row := &rows[pos]
				row.Tags = append(row.Tags, tag)
				if image.Created.After(row.Created) {
					row.Created = image.Created
				}
				continue
			}
			byDigest[image.Digest] = len(rows)
		}
		rows = append(rows, Release{Metadata: image, Tags: tags[idx : idx+1 : idx+1]})
	}
	for _, row := range rows {
		if len(row.Tags) > 1 {
			slices.SortFunc(row.Tags, compareAliases)
		}
	}
	// Preserve the registry client's tag order for ties and undated images.
	slices.SortStableFunc(rows, func(a, b Release) int { return b.Created.Compare(a.Created) })
	return rows
}

// Helpers

func compareAliases(a, b string) int {
	if d := aliasRank(a) - aliasRank(b); d != 0 {
		return d
	}
	if d := semver.Compare(normalized(b), normalized(a)); d != 0 {
		return d
	}
	return strings.Compare(a, b)
}

func aliasRank(tag string) int {
	ver := normalized(tag)
	switch {
	case !semver.IsValid(ver):
		return 3
	case semver.Prerelease(ver) != "":
		return 1
	case semver.Canonical(ver) == ver:
		return 0
	default:
		return 2
	}
}
