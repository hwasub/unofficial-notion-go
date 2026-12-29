# Changelog

### v0.2.15 (2026-12-29)

- `notion.DirectSubpageLinks` follows synced blocks and skips denied targets
  and links in suggested insertions.
- The default `ingest.RenderURL` client skips file signing. Snapshot fetches
  and caller-supplied clients still sign files.
- Titles and list markers follow the text direction. A single fetch or
  download warning uses the singular in English.
- The example image viewer skips hidden images and returns keyboard focus
  to the opener. The starter loads reader assets only on rendered pages
  and KaTeX only for equations.

[Compare v0.2.14...v0.2.15](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.14...v0.2.15)

### v0.2.14 (2026-12-29)

- Correct the credits: some test cases and fixtures come from react-notion-x.
- The code is the same as in v0.2.13.

[Compare v0.2.13..v0.2.14](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.13..v0.2.14)

### v0.2.13 (2026-12-29)

**Upgrading from v0.2.12**

- Use keyed Go literals for structs that gained fields, including
  `ingest.HTTPError`, `ingest.FetchRequest` and `ingest.RequestLimits`.
  Existing snapshots keep their schema version. Refresh cached HTML and
  update the sample script and stylesheet together.
- `notion.BuildPagePaths`, `notion.DirectSubpageLinks` and `ingest.SubpageLinks`
  now include child databases. Mapped children become links and their rows
  leave the parent. Serve `/<slug>/<database-id>` or provide `PageURLs`.
  With no mapping the default is still inline. Set `FetchOptions.LinkChildDatabases`
  to skip child queries and row assets and fall back to public Notion links.
- Check custom styles for heading 4 (`<h5>`), empty headings that now
  disappear, and language classes such as `language-csharp` and
  `language-cpp`. Empty toggles remain visible. Reader colors still inherit
  overrides from `:root`. The host controls its canvas and color scheme.
  Set `--notion-table-width` for wider tables and `--notion-scroll-margin`
  for sticky headers.

**Fetching**

- `GetPage` uses the last page ID in a URL. Ingest tries the URL if the given
  ID is invalid. Empty defaults use `ingest.StandardLimits`. Check settings
  with `ingest.DefaultLimitsFromEnvChecked`. Canceled fetches return 499
  (previously 500). Match errors with `errors.Is` or check the new
  `invalid_page_id` and `canceled` codes.
- Reads retry temporary failures once, including short rate-limit delays.
  Check `PageWarnings.Collections` for skipped queries, failed record loads
  and access denials. Use `FetchRequest.MaxCollectionRows` with `ingest.Fetch`
  or `RequestLimits.MaxCollectionRows` with `ingest.FetchSnapshot`. The default
  is 999 rows per reducer, capped by the page's block limit. Inspect
  `Snapshot.Truncated` and `Snapshot.Errors` before replacing a capture.
- Access denials stop further requests for the record. A `none` role
  applies across differences in case, surrounding whitespace and ID
  hyphenation. Denied pages stay out of `BuildPagePaths`. Both snapshot types
  count explicitly denied content in `DeniedContentBlocks`. Missing references
  still fail by default. Set `FetchOptions.AllowMissingMentions` to accept
  unavailable inline targets. Check `Snapshot.MissingMentions` or call
  `notionapi.MissingBlockIDs` on raw records.
- Fetches stop at direct mentions and avoid unrelated views, row bodies
  and hidden property files. Tables and lists skip unused row covers.
  A row opened as a page skips property files if its database is missing
  or private. The `notion_blocks_missing` event counts malformed IDs in
  `invalid_ids` and omits their values. Snapshots omit editing data, user
  attribution and unreferenced rows from hidden groups. Raw `GetPage` results
  also omit rows that belong only to hidden groups.
  Download assets before storage. Unverifiable or nearly expired signatures
  use a fresh proxy URL when possible. Map exact sources before fallback keys.
- Each database tab uses its own data source. `GetCollectionData` retries
  a grouped query when the saved property type is out of date. A grouped
  query that Notion refuses falls back to the request from v0.2.12. If a
  request beyond 999 rows fails, the rows loaded so far stay.

**Rendering and examples**

- Start with `ingest.RenderURL` or use `Snapshot.RenderSnapshot` and
  `notion.InputForSnapshot` for hosted assets. Use `notion.RenderPageContext`
  for cancellation. Repeated work can hit the output limit. Normalize raw
  records first. A root without a type fails and malformed child blocks
  produce a warning. The renderer checks link and media destinations for
  temporary Notion file URLs and derives image proxy filenames from the
  underlying file. Author text can still contain temporary URLs.
  Messages for HTTP errors and capture errors omit the query and fragment
  of HTTP and HTTPS URLs.
- Tables without a property list show all columns. Cards default to the
  title. Enable `RenderInput.ShowRowProperties` for visible row fields.
  Views distinguish empty, inaccessible and unsupported data. Missing
  relations show a count. Unnamed views no longer show “Database view”.
  Embed captions no longer repeat the link.
- Grouped views use the rows Notion returns for each visible group.
  Stored snapshots distinguish an option named “No value” from an empty
  field and keep unchecked and uncategorized groups separate.
- Calendar and timeline cards omit covers and large icon previews.
- A damaged schema entry or optional page field no longer prevents the
  rest of the page from rendering. A missing root or root type still fails.
- Database views honor configured dates, columns, groups, calculations,
  progress and card settings. Computed numbers omit long floating-point
  tails. Formulas preserve clock times and rollups use loaded records.
  An `or` with a true argument and an `and` with a false argument resolve
  even if another argument is unavailable. Other unsupported expressions
  can leave a cell blank.
  Cache keys for `now()` change each minute.
- Rich text hides pending insertions marked as suggestions.
- Tab to a wide block equation and use the arrow keys to scroll it.
- Equations, spacing, contact links, icons, Drive previews and custom emoji
  survive rendering. Direct media may need a `media-src` policy. Root-relative
  PDF mappings ending in `.pdf` open without a sandbox. Serve them as
  `application/pdf` with `X-Content-Type-Options: nosniff`.
- Narrow screens stack columns. The sample script reveals linked blocks
  inside tabs and toggles and keeps keyboard focus in the viewer. Examples
  accept missing mentions, report incomplete captures and map local files.
  Servers sandbox SVG icons. The starter bounds parallel downloads.

Go 1.27.0 or later is required. Development and CI use Go 1.27.5.

[Compare v0.2.12...v0.2.13](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.12...v0.2.13)

### v0.2.12 (2026-12-27)

- Share date extraction between calendars and timelines. Skip duplicate date
  parsing and unused link mention metadata during rendering.
- Keep the public API and snapshot format compatible with v0.2.11.

[Compare v0.2.11...v0.2.12](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.11...v0.2.12)

### v0.2.11 (2026-12-27)

- Report missing content blocks and inline mentions separately on both snapshot
  types. The optional JSON fields `missing_content_blocks` and `missing_mentions`
  add up to `missing_blocks`. Counts reflect the records after collection repair.
- Keep the existing schema version, strict fetch default and missing block limit.

[Compare v0.2.10...v0.2.11](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.10...v0.2.11)

### v0.2.10 (2026-12-26)

Security. Anyone who can edit a page that you publish could use these to use up
memory or stop the process, so upgrade if you render pages written by others.

- Count the memory that responses take once decoded toward the budget of a page
  fetch, not their length: a response of many small values took up to fifty
  times its length. The budget is 16 responses of the maximum size, at least
  128 MiB. Responses that are refused or cut off count too.
- Refuse a record map that would take more than eight times `MaxRecordMapBytes`
  in memory, or that nests deeper than 128 levels, before it is parsed.
  `BuildPagePaths` and `DirectSubpageLinks` now apply the default limit of
  32 MiB.
- Bound what rendering a page may read to 16 times the size of its record map
  plus 4 MiB. Tables that list a row many times, rows repeated across board
  columns and groups, cells with many values, formulas over long text and
  `replaceAll` took memory or time far beyond the size of the page. A cell
  shows at most 1,000 values.
- Return an error from `RenderPage`, `BuildPagePaths` and `DirectSubpageLinks`
  instead of panicking. A Google Maps address without a path ended the process.
- Collect at most 10,000 assets per page and 1,000 per property value, and
  ignore IDs longer than 64 bytes. Long IDs and property names were copied once
  per file and per view.
- Stop loading databases once the time limit of a fetch has passed.
- Share one HTTP client between clients made by `notionapi.New`. Each call
  left idle connections open. Response headers are limited to 64 KiB, and an
  error response over 64 KiB is not parsed.
- Refuse asset addresses with `.` or `..` path segments or backslashes.
- Check cached HTML against a checksum before it is used, and remove temporary
  files that an interrupted write left in the render cache.
- Build element IDs from letters, digits and `_` only, at most 64 bytes.
- Example servers render two pages at a time and refuse cross-site requests.
  The example CLI stops an asset download at 64 MiB.

**Upgrade notes:** A page with dense or very large responses can now fail with
`max_response_bytes_exceeded` where it was fetched before; raise
`MaxResponseBytes` to allow more. Pages that repeat large content can fail with
`ErrOutputTooLarge`, and `BuildPagePaths` and `DirectSubpageLinks` refuse record
maps over 32 MiB. Cached HTML from earlier versions is rendered again.

[Compare v0.2.9...v0.2.10](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.9...v0.2.10)

### v0.2.9 (2026-12-26)

Security. Anyone who can edit a page that you publish could use these, so
upgrade if you render pages written by others.

- Check the whole address of an embed. Paths with `..`, user names, ports or a
  look-alike path could frame a page of an allowed site other than the embed.
- Send root-relative links written in a page to Notion. They pointed at the site
  that shows the page, so a page could link to paths there such as a sign-out.
- Load external icons and bookmark images over HTTPS only.
- Bound the work one page can cause. Repeated synced blocks, mentions, tables and
  tabs, nested computed values, formulas, equations, text styles and cover
  searches could take gigabytes of memory or run for minutes, and a computed date
  without a start ended the process with a stack overflow.
- Bound a page fetch to 1,000 requests and to eight responses of the maximum
  size (at least 64 MiB). Larger pages fail with `max_response_bytes_exceeded`.
- Keep the render cache in a directory that only the current user can open, and
  turn it off when someone else owns that directory.
- Show only the title of a database row when its view hides every other property.
- Refuse asset downloads from host names without a dot.
- Example servers listen on this computer only and send a content security
  policy.

Rendering.

- Add the formula functions `empty`, `contains`, `test`, `year`, `date`,
  `start`, `end`, `slice`, `join`, `sign`, `ln`, `log2`, `log10`, `exp`, `cbrt`,
  `timestamp` and `fromTimestamp`. `dateAdd` keeps to the end of a month,
  `dateBetween` counts whole elapsed units, and both know weeks and quarters.
- Give linked blocks other than headings an anchor, and give headings and tabs
  that occur twice different IDs.
- Use file properties and external images as card covers, and the cover setting
  of boards.
- Place rows by created and edited time in calendars and timelines, in
  `RenderInput.Location`.
- Show a link or a placeholder for an image that cannot be shown.

Fetching.

- Add `UserTimeZone` to `ingest.FetchOptions` and `notionapi.PageOptions` for
  database filters such as "today".
- Repeat a read once after a server error of Notion.
- Keep the signed URLs that were received when signing some files fails, and sign
  the files of large pages in parallel.

**Upgrade notes:** Cached HTML from earlier versions is rendered again, in
`unofficial-notion-go-<uid>` below the temporary directory; the old
`unofficial-notion-go` directory can be deleted. The stylesheet has a new class,
`notion-anchor`, so update a copied stylesheet. If you sanitize the HTML again,
allow `id` on `span`. `month` and `day` in formulas are still not computed.

[Compare v0.2.8...v0.2.9](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.8...v0.2.9)

### v0.2.8 (2026-12-26)

- Ignore stale cover positions after a page cover has been removed. Use rich-text titles only when they have the expected shape.
- Reduce allocations when normalizing records, validating pages and rendering rich text.
- Stream snapshot cleanup, preserving numeric precision while removing temporary signed URLs. Reject duplicate object keys and excessive nesting during cleanup.
- Add regression tests and benchmarks for rendering and snapshot storage.

[Compare v0.2.7...v0.2.8](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.7...v0.2.8)

### v0.2.7 — 2026-12-24

- The module path is `github.com/hwasub/unofficial-notion-go` again.
- Require Go 1.27.5.
- Load the rows of views grouped by status, person or date, and of groups a
  saved view does not list. Such boards used to be empty.
- Publish pages and links that are databases themselves, and linked databases
  that name their source only in the view. They used to be blank.
- Keep quick filters when a view also has an advanced filter. Rows hidden in
  Notion were published.
- Query each complete database view once and load the missing blocks of long
  pages in parallel.
- Fail the fetch when a database hits a rate limit or timeout instead of
  returning an incomplete page, and report unknown pages as such without
  retrying.
- Write dates and labels with the `Localizer`, and created and edited times in
  the new `RenderInput.Location`.
- Head the title column with its own name, show captions of links and files,
  keep the first line of code, and name images, covers and players for screen
  readers.
- Fix embeds of YouTube, Vimeo and published Google share links, and treat
  `app.notion.com` links as page links.

**Upgrade notes:** Replace `gitlab.com/hwasub/unofficial-notion-go` with
`github.com/hwasub/unofficial-notion-go` in imports. v0.2.2 to v0.2.6 declare
the GitLab path and are retracted under this one. Fetches that used to
succeed with missing database rows can now return a retryable error. A
`Localizer` receives new `notion.*` keys; unknown keys fall back to English.
Change your `LocalizationVersion` when you add translations. Cached HTML from
earlier versions is rendered again.

[Compare v0.2.6...v0.2.7](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.6...v0.2.7)

### v0.2.6 — 2026-12-22

- Add an opt-in bound on blocks Notion does not return, such as a mention of a
  private page or a deleted child. Set `ingest.FetchRequest.MaxMissingBlocks`
  (or `notionapi.PageOptions.MaxMissingBlocks`) to accept a page with up to that
  many gaps. The default stays 0: any gap fails with `missing_blocks`.
- Report accepted gaps. `Snapshot.MissingBlocks` counts them, missing page
  content also adds one `Snapshot.Errors` entry, and
  `notionapi.MissingBlockIDs` lists the IDs.

**Upgrade notes:** Existing calls behave as before. The snapshot gains an
optional `missing_blocks` field; the schema version is unchanged.

### v0.2.5 — 2026-11-30

- Reject overlong page IDs during ingestion and ignore IDs in URL queries and fragments.
- Recover stable download URLs for expired Notion image CDN links and normalize built-in image paths.
- Preserve author-supplied image alt text and invalidate cached HTML from earlier renderers.

### v0.2.4 — 2026-11-22

- Require Go 1.27.4 and update the development and CI toolchains, including
  staticcheck v0.8.2 and `golang.org/x/tools` v0.53.0.
- Render custom emojis in database row titles and linked page titles. User
  mentions still resolve there, and page mentions still stay plain text so
  links do not nest.
- Query each database view once when a collection block lists the same view
  more than once.
- Stop collecting page-content cover candidates once the block budget is
  reached, and skip the scan entirely when no budget remains.
- Compute database groups only for views that render them, and prune dangling
  blocks in place during ingest normalization.
- Update the `fullapp` example to KaTeX 0.19.1.
- Invalidate older disk-rendered HTML by advancing the render-cache version.
- No API or snapshot format changes.

### v0.2.3 — 2026-10-22

- Require Go 1.27.3, which rejects the compromised eMudhra intermediate keys.
- Update the development and CI toolchains to the same security release.
- Keep the system CA store current in consuming applications and rebuild existing
  binaries; updating this module alone does not replace a deployed binary.
- No API, rendering, or snapshot format changes.

### v0.2.2 — 2026-10-17

- Move the canonical module and repository to `gitlab.com/hwasub/unofficial-notion-go`.
- Update Go imports to the GitLab module path when upgrading. Earlier tags retain their original module path.
- Run build, race tests, formatting, vet, and staticcheck in GitLab CI.

### [v0.2.1](https://github.com/hwasub/unofficial-notion-go/tree/v0.2.1) — 2026-10-14

- Load the collection and view records of databases that arrive after the first
  page chunk, such as databases late in a long page or nested in a toggle or
  column. Those databases were previously queried without their view and
  rendered as a placeholder.
- Load the users that mentions and person properties refer to, and render their
  display names instead of `@Person`, including in database row and linked page
  titles. Snapshots keep only each user's ID and name.
- Load the page content that gallery and board cards need when their cover
  comes from the row's page content and the first image lies beyond the short
  prefix the collection query returns. The search covers each row's first 32
  content blocks and loads at most 256 blocks per call, using no more than a
  quarter of the room `MaxBlocks` leaves.
- Give to-do checkboxes an accessible name: the checkbox references its text
  through `aria-labelledby`, and an empty to-do uses the localized
  `notion.todo` label. A to-do rendered more than once, as in a synced block,
  gets a numbered ID so IDs stay unique.
- Render the title of a linked subpage without turning its page mentions into
  links nested inside the subpage link.
- Add `notionapi.Client.LoadReferencedRecords`, which loads the collection,
  view, cover, and user records a record map lacks. `ingest.FetchSnapshot`
  calls it after collection repair, so repaired rows also show user names and
  page-content covers.
- Resolve record IDs through a per-table index. A large page no longer rescans
  every block for each missing ID (seconds of CPU on pages with thousands of
  blocks).
- Treat zero `ingest.RequestLimits` fields as defaults: `MaxBlocks` 0 selects
  5000 and `TimeoutMS` 0 selects 60 seconds, instead of failing almost every
  fetch. `MaxAssets` 0 still returns no assets.
- Compile each formula `replace`/`replaceAll` pattern once per render instead
  of once per row.
- Pin the development toolchain to Go 1.27.2 for its `net/http` security
  fixes.
- Bound rendering of hostile record maps: each collection view block charges
  the rows its views list to a row budget before grouping or rendering them,
  so blocks that repeatedly embed the same large views stop after a few
  copies, and rendering stops at the next block or row once the output passes
  `MaxOutputBytes` instead of after the whole page is built. Each
  `table_of_contents` block reuses one outline, which skips headings deeper
  than the render depth cap.
- Stop content traversals at a fixed depth and make their order deterministic:
  property pointers are followed in property-name order, and collection query
  results no longer depend on JSON key order when both the legacy and current
  forms are present.
- Share record-map helpers across packages, so merging, row-ID extraction, and
  asset-key normalization follow one set of rules.
- Prune the disk render cache only when it may be over budget instead of
  scanning its directory on every write, and hash record maps without copying
  them.
- Invalidate older disk-rendered HTML by advancing the render-cache version.

**Upgrade notes:** Existing signatures are unchanged; `LoadReferencedRecords`
is new. `FetchMissingBlocks` and
`FetchCollections` now also load the referenced collection, view, user, and
cover records. A failure to load collection or view records aborts `GetPage`
only under `ThrowOnCollectionErrors` or a cancelled context; cover and user
records are cosmetic and never fail a page unless `ThrowOnCollectionErrors` is
set. Pages that already hold these records send no extra requests. `NormalizedRecordMap` gains an optional `notion_user` field; the
snapshot schema version is unchanged and readers of earlier snapshots are
unaffected. To-do markup adds `aria-labelledby`/`aria-label` and an `id` on
the text span, so HTML sanitizers must allow those attributes. Refetch stored
snapshots to pick up the new records.

[Compare v0.2.0...v0.2.1](https://github.com/hwasub/unofficial-notion-go/compare/v0.2.0...v0.2.1)

### [v0.2.0](https://github.com/hwasub/unofficial-notion-go/tree/v0.2.0) — 2026-10-05

- Require Go 1.27 or newer. The module's `go` directive is now `1.27.0`, and
  the pinned development toolchain is Go 1.27.1.
- Run CI tests and lint (gofmt, `go vet`, staticcheck) on Go 1.27 only.

**Upgrade notes:** This release contains no API, markup, or snapshot schema
changes. Upgrade your toolchain to Go 1.27 before updating; projects that must
stay on an older Go release should remain on v0.1.4. No external Go
dependencies were added.

[Compare v0.1.4...v0.2.0](https://github.com/hwasub/unofficial-notion-go/compare/v0.1.4...v0.2.0)

### [v0.1.4](https://github.com/hwasub/unofficial-notion-go/tree/v0.1.4) — 2026-09-11

- Recognize current Notion file, image CDN, and image-proxy URLs, recover stable
  attachment identities, and bound nested proxy unwrapping. Signing requests
  use stable sources while retaining aliases for caller asset mappings.
- Validate signed download URLs for page covers, icons, and block assets.
  Storage scrubbing now removes recognized temporary Notion credentials from
  nested record-map values and asset sources without changing the input
  snapshot or removing external URL query parameters.
- Use `https://app.notion.com/api/v3` by default and send an identifiable
  `User-Agent`. Custom API endpoints and explicit header overrides remain
  supported; authentication does not follow redirects.
- Honor inline and linked database title visibility, including per-view
  visibility. Gallery covers support page content, first page content, page
  cover, property, and no-cover settings.
- Hide select and multiselect values absent from an explicitly supplied schema
  option list. Preserve raw property data and retain legacy rendering when
  schema options are missing.
- Invalidate older disk-rendered HTML by advancing the render-cache version.
- Harden asset downloads in all runnable examples: require public HTTPS
  destinations, check resolved addresses and redirects, and disable ambient
  proxies. This policy belongs to the examples, not to the renderer.
- Add regression coverage for current asset formats, credential scrubbing,
  malicious download URLs, gallery covers, hidden titles, and stale options.

**Upgrade notes:** Public Go signatures and the snapshot wire schema remain
compatible, and no external Go dependencies were added. Rebuild `AssetURLs`
from the newly fetched asset identities when refreshing content. Previously
stored snapshots are not rewritten automatically; scrub or refetch them before
republishing. Custom API origin allowlists must permit `app.notion.com`.

Some test cases and fixtures come from
[react-notion-x v8.0.8](https://github.com/NotionX/react-notion-x/releases/tag/v8.0.8).
See the [third-party notices](THIRD_PARTY_NOTICES.md).

[Compare v0.1.3...v0.1.4](https://github.com/hwasub/unofficial-notion-go/compare/v0.1.3...v0.1.4)

### [v0.1.3](https://github.com/hwasub/unofficial-notion-go/tree/v0.1.3) — 2026-08-12

- Required HTTPS for private Notion API base URLs, except literal loopback
  addresses used by local tests.
- Prevented authentication cookies from following redirects and disabled
  ambient proxy inheritance for the default Notion HTTP client.
- Added bounded HTTP server settings and root-scoped asset reads to runnable
  examples, and restricted ephemeral cache directories to their owner.

[Compare v0.1.2...v0.1.3](https://github.com/hwasub/unofficial-notion-go/compare/v0.1.2...v0.1.3)

### [v0.1.2](https://github.com/hwasub/unofficial-notion-go/tree/v0.1.2) — 2026-07-25

- Expanded internal page navigation to aliases, mentions, rich-text references,
  database rows, and explicit image hyperlinks.
- Improved nested collection hydration and collection presentation, including
  property wrapping, normalized titles, URL labels, grouping, and formulas.
- Made tab content progressively available without JavaScript; the sample
  script now enhances it into an interactive tab interface.
- Fixed heading-anchor and table-of-contents traversal edge cases and hardened
  malformed or cyclic record-map handling.
- Updated all runnable examples to match the navigation, asset, styling, and
  interaction contracts.

[Compare v0.1.1...v0.1.2](https://github.com/hwasub/unofficial-notion-go/compare/v0.1.1...v0.1.2)

### [v0.1.1](https://github.com/hwasub/unofficial-notion-go/tree/v0.1.1) — 2026-07-10

- Added snapshot schema and page-identity validation for stored or transported
  snapshots.
- Prevented incomplete block snapshots and surfaced bounded collection-repair
  failures through structured errors and truncation flags.
- Hardened upstream response validation, cancellation, collection fetching, and
  render-cache limit isolation.
- Kept the `ingest` and `notion` snapshot wire formats explicitly compatible.

[Compare v0.1.0...v0.1.1](https://github.com/hwasub/unofficial-notion-go/compare/v0.1.0...v0.1.1)

### [v0.1.0](https://github.com/hwasub/unofficial-notion-go/tree/v0.1.0) — 2026-06-25

- Added public render input and output limits.
- Rendered the root page title with a stable heading contract.
- Reported collection-repair truncation and other non-fatal ingest problems.
- Hardened render caching, JSON response handling, and example asset budgets.

Earlier pre-`v0.1.0` releases are available on the
[tags page](https://github.com/hwasub/unofficial-notion-go/tags).
