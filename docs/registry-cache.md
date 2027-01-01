# Release picker cache

Twice uses the standard OCI registry API and your Docker login. Once it
has a complete tag list, the [picker](../internal/ui/releases.go) can show
historical rows immediately and [schedule checks](../internal/registry/scan.go)
for the tags most likely to have changed.

## What to remember

| Data | Key | Lifetime |
| --- | --- | --- |
| Tag names | Registry and repository | Keep the current one-minute in-memory list. Fetch all pages on first access, expiry or explicit refresh. |
| Last observed tag association | Registry, repository and exact tag | Persist the full top-level digest, last successful check, last observed move and count of consecutive unchanged checks. Apply the schedule below. |
| Image creation date | Registry, repository, full digest and platform | Reuse the existing persistent date cache. A new platform needs its own date. |

The [OCI tag list](https://github.com/opencontainers/distribution-spec/blob/main/spec.md#listing-tags)
reveals additions and deletions. A tag can move while the list stays
identical. Use a [manifest HEAD request](https://github.com/opencontainers/distribution-spec/blob/main/spec.md#checking-if-content-exists-in-the-registry)
to check an association. Fall back to the existing manifest lookup if HEAD
is unsupported. Fetch creation metadata only for missing digest/platform
pairs, sharing the work across aliases. A date lookup for another platform
leaves the tag's schedule unchanged unless it discovers a move.

## When to check a tag

Use the first matching rule. A fresh list means a successful registry
listing, including every page. Returning from a preview within the
one-minute window can reuse the same scan.

| Condition | Refresh policy |
| --- | --- |
| Explicit `r` refresh | Relist and verify every tag. Reuse known dates and respect any registry cooldown. |
| New, reappearing, or missing a usable digest | Resolve immediately. |
| Running or saved tag, a floating name (`latest`, `main`, `master`, `stable`, `staging`, `production`, `prod`, `dev`, `nightly`, `edge`), a partial version such as `v2` or `2.4`, or any tag seen moving within 30 days | Verify on each fresh list, together with all known aliases for that digest. |
| Other names with no history of stability | Recheck after one hour. If unchanged, enter the schedule below. |
| Full version, commit tag or other stable name, including historical aliases | Recheck after 24 hours, then 7 days after an unchanged check, then every 30 days after another unchanged check. |

Measure each interval from the last successful registry check. Reading the
cache never advances that clock. Use the same rule for a newly published tag
on a five-year-old image as for a new build. Spread scheduled checks across
the last 20% of each interval using a deterministic offset per tag. This
avoids synchronizing all entries after a cold scan. First discovery does
not count as a move.

After a long absence, many entries can be due together. Limit routine
historical checks to 25 per fresh list, taking the oldest deadlines first.
The intervals above are scheduling targets, not guaranteed maximum ages.
New tags, active groups, conflicts, explicit refreshes and deployment
checks bypass this budget.

## Handling overlapping tags

Sharing a digest is normal. If each build has a version and a commit tag,
checking every shared digest on every visit would rescan the entire history.
Instead, use the following rules.

1. Build a reverse index from each digest to its known tags. Show the
   cached rows for names present in the current list immediately.
2. Queue new tags, active groups and due entries. Prioritize the cursor,
   running release and visible rows among those needing work. Scrolling
   alone never expires a historical tag.
3. If a tag joins a group, leaves it, disappears or changes digest, check
   the surviving members of both the previous and new groups in the same
   scan. Deduplicate by tag, including in-flight and completed work.
4. Rebuild rows as evidence arrives. Preserve the selected tag by name.
   Reset the moved tag's stability count and mark it as moving. Do not
   penalize an unchanged version just because a floating alias moved away.

For example, yesterday `v1.4.1`, `sha-abc1234` and `latest` pointed at A.
Today `latest` points at B alongside `v1.4.2` and `sha-def5678`. Check all
five names once, split the rows and reuse A's date. On later visits only
the B group needs routine checks, unless A is deployed, saved or due.

## Failure and deployment behavior

- Show how many results came from cache and how many checks remain. Keep
  the running star dependent on a checked tag matching the live digest.
  A historical tag can look stale until it is rechecked.
- On a failed or incomplete list, never infer deletions or display private
  tag names from disk. On a failed tag lookup, preserve the last successful
  association as unverified. Never extend its expiry. Keep the existing
  per-registry backoff, concurrency limits and cancellation behavior.
- Always resolve the exact selected tag at preview and again under the
  project lock. If its digest differs, invalidate the preview, refresh the
  affected groups and require a new confirmation. Keep saved redeploys
  and promotions pinned to their verified digests.
- Use a private, versioned index per repository under
  `<state_dir>/cache/registry/`. Hash tag names for lookup. Batch writes
  and atomically replace the index, merging newer observations from other
  sessions under a short lock. A pending alias check survives a merge
  until a newer observation supersedes it. If the lock is still busy after
  100 ms, skip the write and keep the updated digests and pending checks
  in memory for the next successful listing. Discard deleted associations
  after a complete list.
  Never store credentials or manifests.
  A missing, invalid or unwritable cache must leave live browsing available.

## Verification

- In the [500-tag test](../internal/registry/scan_test.go), a fresh client
  with five active names, warm dates and no other work due makes three
  listing requests and five manifest checks. After two days it makes
  33 requests including the historical budget. A full refresh makes 503.
  These counts exclude authentication and retries. The first scan still
  has to discover all 500 associations.
- Test moved, deleted, reappearing and newly overlapping tags. Verify that
  a historical pair stays cached, a changed group is rechecked once and
  a failed lookup never refreshes its timestamp.
- Use a fake clock for expiry and cooldown tests. Verify that `r` forces
  all checks and that a tag moved between visits or during confirmation
  cannot deploy without review.
