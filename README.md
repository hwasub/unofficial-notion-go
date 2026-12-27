# unofficial-notion-go

[![Go Reference](https://pkg.go.dev/badge/github.com/hwasub/unofficial-notion-go.svg)](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go)
[![CI](https://github.com/hwasub/unofficial-notion-go/actions/workflows/ci.yml/badge.svg)](https://github.com/hwasub/unofficial-notion-go/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Fetch public Notion pages and render them as safe, static HTML from Go.

The module has zero third-party dependencies and uses only the Go standard
library. It provides the pieces needed to:

- fetch a public page through Notion's internal web API;
- normalize the response into a stable snapshot;
- discover images and files for download to caller-controlled storage;
- render sanitized HTML with page navigation and database views; and
- serve a version-matched, embedded stylesheet.

## Status

Experimental and **pre-1.0**: the public API may change between minor versions
until a v1.0.0 release. Pin the module version and read the
[changelog](#changelog) before upgrading.

This project is not affiliated with Notion and does not use Notion's official
REST API at `api.notion.com`. It calls internal endpoints under
`app.notion.com/api/v3`, which may change or stop working without notice.

Review Notion's current terms and policies before using this library in a
product. Callers are responsible for permissions, rate limiting, data handling,
and compliance with Notion's terms.

## Quick start

### Requirements

- Go 1.27.5 or newer and an up-to-date system CA store.
- A public Notion page URL. Confirm that the page opens in a private browser
  window without signing in.
- Network access to `app.notion.com`. Asset downloads also go to the hosts in
  `AssetSnapshot.SignedURL`, such as `file.notion.so` and
  `img.notionusercontent.com`.

### Try the starter app

The quickest way to see the complete flow is to run the included starter app.
It fetches a page, downloads its assets, serves the embedded stylesheet, and
keeps linked pages navigable:

```sh
git clone https://github.com/hwasub/unofficial-notion-go.git
cd unofficial-notion-go
go run ./examples/fullapp
```

Open <http://localhost:8080/>, paste a public page URL, and select **Render**.
The starter app is intentionally small and is suitable as a reference, not as a
production deployment.

### Add the module to your application

Install the current release explicitly:

```sh
go get github.com/hwasub/unofficial-notion-go@v0.2.12
```

The following program fetches one page, renders its text and external content,
and writes `page.html` together with the matching `notion.css`:

```go
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run . <public-notion-page-url>")
	}

	req := ingest.FetchRequest{
		URL:       os.Args[1],
		MaxAssets: 200,
	}
	limits := ingest.RequestLimitsForRequest(
		req,
		ingest.DefaultLimitsFromEnv(),
	)
	snapshot, err := ingest.FetchSnapshot(
		context.Background(),
		req,
		limits,
		ingest.FetchOptions{},
	)
	if err != nil {
		log.Fatal(err)
	}

	recordMap, err := json.Marshal(snapshot.Page.RecordMap)
	if err != nil {
		log.Fatal(err)
	}
	renderedHTML, err := notion.RenderPage(notion.RenderInput{
		RecordMap: recordMap,
		PageID:    snapshot.RootPageID,
	})
	if err != nil {
		log.Fatal(err)
	}

	document := `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="stylesheet" href="notion.css">
</head>
<body><main class="notion-body-wrap">` + renderedHTML + `</main></body>
</html>`

	if err := os.WriteFile("page.html", []byte(document), 0o644); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("notion.css", []byte(notion.StyleCSS()), 0o644); err != nil {
		log.Fatal(err)
	}
}
```

Run it with:

```sh
go run . "https://www.notion.so/<public-page>"
```

For safety, Notion-hosted images and files are not emitted until you download
them and supply caller-controlled URLs through `RenderInput.AssetURLs`. See
[Asset handling](#asset-handling), or use the starter app for a complete,
runnable implementation.

## Packages

Most applications should start with `ingest` and `notion`:

| Package | Use it for |
| --- | --- |
| [`ingest`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/ingest) | Fetching and normalizing a page, repairing collection data, discovering assets, and applying request limits. |
| [`notion`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/notion) | Rendering snapshots as sanitized HTML, building page links, validating stored snapshots, and serving the embedded CSS. |
| [`notionapi`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/notionapi) | Direct access to low-level internal endpoints when the high-level snapshot workflow is not enough. |

Internal helpers — ID parsing, asset identities, request coalescing, and
record-map utilities — live under `internal/` and are not part of the public
API.

This repository does not provide a snapshot HTTP endpoint. If an application
needs a remote ingestor service, that service and its route contract are caller
responsibilities.

## Runnable examples

The [`examples`](examples/) directory contains three end-to-end programs:

- [`cli`](examples/cli/) exports `index.html`, assets, CSS, and the sample
  interaction script to a directory.
- [`server`](examples/server/) fetches and renders pages on demand and keeps
  downloaded assets in memory.
- [`fullapp`](examples/fullapp/) is a copyable starter with on-disk assets,
  internal page navigation, styling, interactions, and KaTeX support.

```sh
go run ./examples/cli -url "https://www.notion.so/<public-page>" -out ./out
go run ./examples/server
go run ./examples/fullapp
```

See the [examples guide](examples/README.md) for flags, behavior, and production
hardening notes.

## Supported blocks

The renderer covers the common public Notion block types: paragraphs and the
four heading levels; bulleted, numbered, and to-do lists; quotes, callouts,
toggles, and dividers; buttons; code (with a `language-*` class) and equations;
tables and database collection views; images, video, audio, files, PDFs,
bookmarks, tweets, Google Drive files, and the common embed providers; columns,
breadcrumbs, table of contents, synced blocks, tabs, and subpage links. Unknown or unsupported block types degrade to a safe
default (a titled link when one is available) rather than failing the render.

## Stylesheet and JS

`RenderPage` emits semantic HTML and `notion-*` classes. It emits no `<style>`
or `<script>` elements, but sets `style` attributes for column widths, covers,
timelines and embeds, so a content security policy needs
`style-src 'unsafe-inline'`. The canonical stylesheet for those classes ships embedded in
the `notion` package and is returned by `notion.StyleCSS()`, so it always
matches the renderer version you build against. Serve it (or write it to a
file) however your app prefers:

```go
http.HandleFunc("/notion.css", func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	io.WriteString(w, notion.StyleCSS())
})
```

```html
<link rel="stylesheet" href="/notion.css">
<script defer src="/notion.js"></script>

<main
  class="notion-body-wrap"
  data-collection-lightbox-labels
  data-lightbox-previous="Previous"
  data-lightbox-next="Next"
  data-lightbox-close="Close"
  data-lightbox-label="Image viewer">
  <!-- RenderPage output goes here. -->
</main>
```

The stylesheet is self-contained: design tokens included, no external imports
or webfonts, and it works as a single file. It supports light and dark themes —
set `data-theme="dark"` (or `"light"`) on the document root to force one, or
leave the attribute off to follow the reader's `prefers-color-scheme`. To use
webfonts (for example Pretendard and JetBrains Mono), load them yourself and
override the `--font-sans` / `--font-mono` variables:

```css
@import url('https://cdn.jsdelivr.net/gh/orioncactus/pretendard@v1.3.9/dist/web/variable/pretendardvariable-dynamic-subset.min.css');
@import url('https://fonts.googleapis.com/css2?family=JetBrains+Mono:ital,wght@0,400;0,500;0,600;1,400&display=swap');

:root {
  --font-sans: 'Pretendard Variable', Pretendard, system-ui, sans-serif;
  --font-mono: 'JetBrains Mono', ui-monospace, monospace;
}
```

A small sample interaction script, [`examples/notion.js`](examples/notion.js),
covers the renderer's `data-*` hooks: Notion tabs, multi-view database tabs,
image lightboxes, code-copy buttons, and optional KaTeX hydration when
`window.katex` is present. The HTML and stylesheet work without it. Treat the
script as a starting point and adapt interactions to your own site.

`examples/fullapp` serves `notion.StyleCSS()` directly and embeds the sample
interaction script with `go:embed`, while loading KaTeX CSS/JS from a pinned
CDN URL.

### Code highlighting

Code blocks are emitted as plain, escaped `<pre><code class="language-…">`
elements; the renderer does not color syntax server-side. Apply your own CSS or
add a client-side highlighter such as [Prism.js](https://prismjs.com) to
colorize them. The embedded stylesheet already styles a Prism-compatible code
surface.

## Rendering Contract

The renderer returns static HTML and intentionally degrades unsafe or unsupported
surfaces. It does not execute provider HTML or scripts. Notion-hosted files
should be downloaded and served by the caller; public rendered HTML should use
caller-controlled asset URLs instead of direct signed Notion URLs.

### Page navigation

Page aliases, mentions, and database row titles become links only when the
caller supplies their destinations. `BuildPagePaths` discovers renderable page
records and referenced page IDs from a normalized record map:

```go
pagePaths, err := notion.BuildPagePaths(recordMap, snapshot.RootPageID)
if err != nil {
	return err
}

html, err := notion.RenderPage(notion.RenderInput{
	RecordMap:    recordMap,
	PageID:       snapshot.RootPageID,
	PagePaths:    pagePaths,
	ResourceSlug: "render", // emits /render/<page-id>
})
```

Applications that use query routes or external destinations can instead set
`RenderInput.PageURLs`. Explicit URLs take precedence over generated
`PagePaths` and are restricted to safe HTTP(S) or root-relative URLs. The
runnable server examples map discovered pages to `/render?id=<page-id>`; the
static CLI links them to their public Notion destinations.

### Asset handling

Notion-hosted file URLs are temporary. The official API documents
[file URLs](https://developers.notion.com/reference/file-object) as short-lived
URLs that should not be cached or statically referenced, and the unofficial web
API follows the same practical constraint. Treat every `AssetSnapshot.SignedURL`
as an immediate download URL, not as a URL to persist or expose in public HTML.

Current `file.notion.com`, `img.notionusercontent.com`, and Notion image-proxy
URLs are normalized to stable identities where possible. `AssetSnapshot.Source`
may therefore be an `attachment:` identity rather than a downloadable URL.
Use `SignedURL` for immediate downloads and `Source` for mapping stored assets.
Unknown temporary Notion URLs without a recoverable identity are removed during
storage scrubbing; external URLs retain their query parameters.

The renderer performs no network requests. Authentication, storage, delivery,
and application-specific access controls remain the caller's responsibility.
The runnable examples use a public-HTTPS-only asset downloader with DNS and
redirect checks and do not inherit proxy environment variables. Applications
with different network requirements should supply their own download policy.

The intended asset flow is:

1. Call `ingest.FetchSnapshot` to obtain a `Snapshot`.
2. Iterate over `snapshot.Assets` and download each asset from
   `asset.SignedURL` when present. If signing failed, the snapshot remains
   usable but the asset may be unavailable until a later fetch.
3. Store the downloaded bytes in caller-controlled storage, such as a local
   static directory, object storage bucket, CDN, or authenticated media proxy.
4. Build `RenderInput.AssetURLs` from each asset key to the caller-controlled
   URL, then call `RenderPage`.
5. Before persistence, convert the result to the wire-compatible
   `notion.Snapshot`, validate it, and call `ScrubSnapshotForStorage` to remove
   ephemeral signed URLs from both `snapshot.Assets` and the record map.

`/notion-assets/` is only an example prefix used in tests and sample render
inputs. This library does not register an HTTP route or serve files from that
path. A production application must implement the storage and serving behavior
behind whatever public URL it places in `RenderInput.AssetURLs`.

`RenderInput.AssetURLs` accepts caller-controlled URLs keyed by the asset
identity. For robust rendering, map assets by `asset.BlockID`; for file
properties, rich-text asset links, and custom emoji, also map by `asset.Source`
or by the source URL without its query string.

```go
assetURLs := map[string]string{}
for _, asset := range snapshot.Assets {
	// Download asset.SignedURL now, store it yourself, and return a stable URL.
	publicURL, err := storeNotionAsset(ctx, asset)
	if err != nil {
		// Surface this through RenderInput.Warnings or your own logs.
		continue
	}
	assetURLs[asset.BlockID] = publicURL
	assetURLs[asset.Source] = publicURL
}

recordMap, err := json.Marshal(snapshot.Page.RecordMap)
if err != nil {
	return err
}

html, err := notion.RenderPage(notion.RenderInput{
	RecordMap: recordMap,
	PageID:    snapshot.RootPageID,
	AssetURLs: assetURLs,
})
```

`ingest.Snapshot` is the fetch-oriented type; `notion.Snapshot` is its
wire-compatible storage and rendering counterpart. Convert, validate, and
scrub a freshly fetched snapshot before persistence:

```go
snapshotJSON, err := json.Marshal(snapshot)
if err != nil {
	return err
}

var storedSnapshot notion.Snapshot
if err := json.Unmarshal(snapshotJSON, &storedSnapshot); err != nil {
	return err
}
if err := notion.ValidateSnapshot(&storedSnapshot, snapshot.RootPageID); err != nil {
	return err
}
safeSnapshot, err := notion.ScrubSnapshotForStorage(&storedSnapshot)
if err != nil {
	return err
}
// Persist safeSnapshot, which contains no signed Notion URLs.
```

When reading a `notion.Snapshot` back from caller-owned storage or transport,
validate it again against the requested page identity before rendering it. Its
record map is already a `json.RawMessage`, so it can be passed directly to
`RenderInput.RecordMap`.

If an asset URL is missing from `AssetURLs`, the renderer will not fall back to
the original Notion-hosted URL. It will omit the media or render an unavailable
file placeholder instead, so expired signed URLs and private Notion asset links
are not leaked into public output.

#### Unsafe signed URL rendering

For local debugging only, `RenderInput.UnsafeRenderNotionSignedURLs = true`
forces the renderer to emit Notion-hosted signed asset URLs from the record map
or original source when no `AssetURLs` entry exists.

```go
html, err := notion.RenderPage(notion.RenderInput{
	RecordMap: recordMap,
	PageID:    pageID,

	// Local debugging only. Never enable this in production.
	UnsafeRenderNotionSignedURLs: true,
})
```

Do not enable this option in production. It can leak private, short-lived asset
credentials into public HTML, produce pages that break after URL expiry, and
bypass the caller-controlled asset proxy/storage contract above.

### Referenced users

User mentions, person properties, and user mentions in database row and
linked page titles render the user's display name.
`ingest.FetchSnapshot` loads the users a page refers to and keeps only their ID
and display name in `NormalizedRecordMap.NotionUser`; email addresses, profile
photos, and account fields are dropped before the snapshot is returned. A user
whose record is unavailable renders as `@Person`.

## Production checklist

Before exposing rendered pages to users:

1. Keep finite fetch and render limits; the library defaults are a useful
   baseline.
2. Inspect `Snapshot.Errors`, `Snapshot.Truncated`, and `Snapshot.MissingBlocks`
   so partial page, asset, or collection results are visible to operators and
   readers. Before removing a previously linked page, check
   `Snapshot.MissingContentBlocks`. A missing child or synced block can hide
   a whole subtree. `Snapshot.MissingMentions` counts unavailable targets of
   inline mentions only. If an older snapshot gives a total without a
   breakdown, treat those gaps as unclassified.
3. Download signed asset URLs immediately, store the bytes on an origin you
   control, and pass only those stable URLs to `RenderInput.AssetURLs`.
4. Map linked pages through `RenderInput.PageURLs` or a route backed by
   `BuildPagePaths`.
5. Serve `notion.StyleCSS()` from the same module version as the renderer and
   copy only the interactions your application needs from `examples/notion.js`.
6. Convert fetched results to `notion.Snapshot`, validate them, and call
   `ScrubSnapshotForStorage` before persistence.
7. Add application-level timeouts, caching, rate limits, content-security
   policy, asset content-type controls, and logging.
8. Set `ingest.FetchOptions.UserTimeZone` and `RenderInput.Location` to your
   readers' time zone. The defaults are `America/New_York` for database filters
   such as "today" and UTC for created and edited times.
9. Do not use `notionapi.WithAuthToken` for pages that people you do not trust
   can edit. A page can name any block, page or database, and the client loads
   whatever the token can read.
10. Run one fetch or render per few hundred megabytes of memory. With the
    default limits a fetch may hold about 240 MiB of decoded responses and a
    render about 256 MiB of parsed record map.

## Troubleshooting

- **The page cannot be fetched:** verify that the exact URL opens in a private
  browser window without an account. Private or workspace-only pages are not
  available to the default high-level client.
- **Images or files are missing:** this is the safe default. Download each
  `AssetSnapshot.SignedURL` and populate `RenderInput.AssetURLs`; do not persist
  or publish signed Notion URLs.
- **Tabs, lightboxes, or copy buttons do nothing:** static HTML and CSS work
  without JavaScript, but those enhancements require the hooks demonstrated in
  [`examples/notion.js`](examples/notion.js).
- **Subpages or database rows are not navigable:** provide `PageURLs`, or use
  `BuildPagePaths` together with a matching application route.
- **An upgrade changes markup or behavior:** keep the module pinned, review the
  entries below, and compare the relevant version tags before upgrading.

## Changelog

This section summarizes user-visible changes. Follow the linked comparisons for
the complete code history.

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

The compatibility review references upstream
[react-notion-x v8.0.8](https://github.com/NotionX/react-notion-x/releases/tag/v8.0.8)
and its current asset and collection behavior. Application infrastructure and
storage integrations remain outside this library.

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

## License

MIT
