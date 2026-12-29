# unofficial-notion-go

[![Go Reference](https://pkg.go.dev/badge/github.com/hwasub/unofficial-notion-go.svg)](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go)
[![CI](https://github.com/hwasub/unofficial-notion-go/actions/workflows/ci.yml/badge.svg)](https://github.com/hwasub/unofficial-notion-go/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Fetch a public Notion page from Go, save a snapshot or render an HTML
fragment. The module uses only the Go standard library. The renderer runs
offline and includes a stylesheet for the HTML it produces.

This is an independent, pre-1.0 project. It uses Notion's undocumented web
endpoints at `app.notion.com/api/v3`. They can change without notice. Check
that you have permission to publish the content and review Notion's terms.

## Install

Use Go 1.27 or later. Pin the release in your Go module and review the
[changelog](CHANGELOG.md) before upgrading.

```sh
go get github.com/hwasub/unofficial-notion-go@v0.2.15
```

To try the reader without writing code, run this command from the repository
root, then open <http://127.0.0.1:8080/> and paste a public Notion link.

```sh
go run ./examples/fullapp
```

The [starter app](examples/fullapp/) downloads page assets to disk and serves
them locally. The [examples guide](examples/README.md) also covers a static
exporter and a server that keeps assets in memory.

## First page

Save this as `main.go`, replace the example URL with a page that opens in a
private browser window, and run `go run main.go`.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/hwasub/unofficial-notion-go/ingest"
)

func main() {
	url := "https://www.notion.so/067dd719a912471ea9a3ac10710e7fdf"
	body, err := ingest.RenderURL(context.Background(), url, ingest.FetchOptions{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(body)
}
```

This prints a fragment with the page title, content and capture warnings.
With the default client, `RenderURL` skips file signing. It keeps temporary
Notion file URLs out of link destinations and media sources and preserves
author text, including captions and alt text. Use the starter for images
and navigation.

## Common tasks

### Fetch a snapshot and render it later

1. Call [`ingest.Fetch`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/ingest#Fetch)
   with a context, a `FetchRequest` and `FetchOptions`. Set `URL` or `PageID`.
   A valid ID takes precedence. If the ID is invalid, the URL is tried.
2. Call `fetched.RenderSnapshot()` to get a [`notion.Snapshot`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/notion#Snapshot).
   This encodes only the normalized record map and copies the metadata.
   Check errors at each step.
3. Validate with `notion.ValidateSnapshot(snapshot, expectedPageID)`. Download
   the assets, then persist the copy returned by
   `notion.ScrubSnapshotForStorage(snapshot)`. This clears signed URL fields
   and replaces a signed Notion file URL stored as a complete record value
   or asset source with its stable source, or an empty string if unavailable.
   Author text can still include temporary URLs. Restrict access to the stored page.
4. Decode stored JSON into `notion.Snapshot` and validate again. Start with
   `input := notion.InputForSnapshot(snapshot)`. It supplies the page ID,
   record map and warnings. Set your URLs and call `notion.RenderPage(input)`.

The [runnable examples](notion/example_test.go) use an in-memory client.
For raw records, [`notionapi.Client.GetPage`](https://pkg.go.dev/github.com/hwasub/unofficial-notion-go/notionapi#Client.GetPage)
returns wrapped records. Apply `ingest.NormalizeRecordMap` before encoding
them as JSON for `RenderInput.RecordMap`. A root without a type fails to render.

### Serve images and files

For each returned asset, download `SignedURL` immediately. A missing URL may
mean signing failed. Use `Source` as the stable identity. It can be an
`attachment:` identifier. Store the bytes and register your URL under each
key returned by `notion.AssetSnapshot.Keys()`. These include the block ID
with any role suffix, the source and its query-free HTTP URL. Always assign
exact block and source keys. Database file cells use the source for lookup.
Assign the query-free alias only if it is empty.
For local exports, mapped URLs can also be `assets/<filename>` with ASCII
letters, digits, underscores, hyphens and non-leading dots. Deduplicate
downloads by exact source since two queries can identify different files.

Assign the map to `RenderInput.AssetURLs`. Append a
`RenderWarningAssetDownloadErrors` warning for failed downloads. The
[example helper](examples/internal/reader/input.go) shows both steps.
The library registers no asset or snapshot HTTP routes.

Serve a mapped root-relative path ending in `.pdf` with `Content-Type: application/pdf`
and `X-Content-Type-Options: nosniff`. The renderer embeds these paths without
a sandbox so that Chromium can open its PDF viewer. Use a path without `.pdf`
for a plain download link. Players for direct HTTPS video and audio links can
load metadata from external hosts. Limit them with a `media-src` policy.

### Link pages

Set `RenderInput.PageURLs` to a map from normalized page IDs to trusted
root-relative or HTTP(S) destinations. The example servers use
`/render?id=<page-id>`. To use path routes, assign the result of
`notion.BuildPagePaths` to `PagePaths` and set `ResourceSlug`. The root uses
`/<slug>` and other pages use `/<slug>/<page-id>`. Explicit URLs take
precedence. Use `DirectSubpageLinks` for immediate children. These helpers
include child databases. A mapped child opens as a link, so serve that
destination separately. With `LinkChildDatabases`, relations and rollups use
targets Notion already supplied, so missing targets can leave a count or a
blank rollup. `BuildPagePaths` excludes explicitly denied targets. Check
access before offering or following a link.

### Style a page

Serve `notion.StyleCSS()` as `text/css` and link it from your document.
Include a viewport meta tag. Center the fragment in a container about
720 px wide. The hosting page sets its own background, margins and width.

- The reader follows the system color scheme. Set `data-theme="light"` or
  `data-theme="dark"` on the document root to force a theme. The stylesheet
  uses CSS `light-dark()` and leaves host variables and form controls alone.
- Set `--notion-font-sans` or `--notion-font-mono` on an ancestor. Existing
  `--font-sans` and `--font-mono` overrides also work. Set the document or
  content language to Korean for word-based wrapping.
- Tables scroll inside the container. Set `--notion-table-width` on
  `.notion-body` to opt into a wider top-level database table. Set
  `--notion-scroll-margin` to clear a sticky header.
- Color variables such as `--fg` and `--accent` inherit from `:root` or a
  reader ancestor. For instance, set `--accent: #4169e1` on `.notion-body`.
  The local defaults in [style.css](notion/style.css) use the prefix
  `--_default-`. Drop the `_default-` part when overriding them.
- To use your own palette, add `data-notion-theme="inherit"` to the document
  root and supply the theme variables in the first rule of
  [style.css](notion/style.css) along with your color scheme.
- Load [notion.js](examples/notion.js) for keyboard-accessible tabs, the
  image viewer, code copying and optional KaTeX rendering. Without it all
  tab panels remain readable. If your script will initialize tabs, you can
  add `data-notion-enhance` to an ancestor before first paint to briefly
  hide inactive panels. Omit it when scripts may be disabled.

## Options

| Option | Effect |
| --- | --- |
| `FetchRequest.MaxAssets`, `MaxBlocks`, `TimeoutMS` | Override defaults for `Fetch`. Zero keeps the default. |
| `FetchRequest.MaxMissingBlocks` | Allow up to 100 missing references. Zero rejects missing content and, by default, missing mentions. |
| `FetchRequest.MaxCollectionRows` | Set rows per reducer for `Fetch`. The default is 999, capped by `MaxBlocks`. Use `RequestLimits.MaxCollectionRows` with `FetchSnapshot`. |
| `FetchOptions.AllowMissingMentions` | Allow missing inline targets without using the missing content allowance. |
| `FetchOptions.Client` | Supply your own `PageClient`. The default client reads public pages anonymously. |
| `FetchOptions.UserTimeZone` | Select the time zone for database filters such as today. The default client uses America/New_York. |
| `FetchOptions.LinkChildDatabases` | Fetch nested full-page databases as links with a title and icon. The snapshot remembers this choice. Set `RenderInput.LinkChildDatabases` to link older snapshots too. Links with no mapping open the public Notion page. The root and inline views still show rows. |
| `RenderInput.ShowRowProperties` | Show visible, nonempty database fields below a row page title. Requires its parent schema. |
| `RenderInput.Location` | Display created and edited times in this zone. The default is UTC. |
| `RenderInput.T` | Translate interface text. Return the supplied fallback for unknown keys. |
| `RenderInput.LocalizationVersion` | Change this when translations used by `RenderPageCached` change. |

## Limits and incomplete pages

`ingest.StandardLimits()` and an empty `ingest.DefaultLimits{}` use the
built-in values. Both `ingest.DefaultLimitsFromEnv()` and
`ingest.DefaultLimitsFromEnvChecked()` read the variables below. Unset or
invalid values use the defaults. The checked version also returns an error
naming invalid settings.

| Environment variable | Default | Meaning |
| --- | ---: | --- |
| `NOTION_INGESTOR_MAX_ASSETS` | 200 | Asset references returned |
| `NOTION_INGESTOR_HARD_MAX_ASSETS` | 500 | Ceiling for asset overrides |
| `NOTION_INGESTOR_MAX_BLOCKS` | 5,000 | Blocks allowed per fetch |
| `NOTION_INGESTOR_HARD_MAX_BLOCKS` | 10,000 | Ceiling for block overrides |
| `NOTION_INGESTOR_TIMEOUT_MS` | 60,000 | Fetch timeout, clamped to 1–300 seconds |
| `NOTION_INGESTOR_MAX_RESPONSE_BYTES` | 15,728,640 | Maximum bytes in one upstream response |

For custom ceilings, resolve `ingest.RequestLimitsForRequest(req, defaults)`
and pass that result to `ingest.FetchSnapshot`. This lower-level function
uses its explicit limits and reads only the ID and URL from the request.
In a literal `RequestLimits`, `MaxAssets: 0` returns no assets.

A block limit stops the fetch. Check `Errors` and `Truncated` for partial
media and database results. If a referenced block is missing, check page
sharing and deleted links. For missing inline references alone, set
`AllowMissingMentions`. Increase `MaxMissingBlocks` only if missing page
content is acceptable. Before pruning children, check both
`MissingContentBlocks` and `DeniedContentBlocks` because either can hide a
subtree. `MissingMentions` counts absent inline mention targets. Older
snapshots may have only a total in `MissingBlocks`. An explicit denial
(`role: none`) is final. It does not count as missing or consume the
missing-block allowance.

This example tolerates inaccessible mentions while requiring all page content.
It checks for incomplete views and passes the request context to rendering.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

func main() {
	ctx := context.Background()
	req := ingest.FetchRequest{PageID: "067dd719a912471ea9a3ac10710e7fdf", MaxCollectionRows: 2000}
	page, err := ingest.Fetch(ctx, req, ingest.FetchOptions{
		AllowMissingMentions: true,
		LinkChildDatabases:   true,
	})
	if err != nil {
		log.Fatal(err)
	}
	if page.MissingMentions > 0 || page.Truncated.Collections || len(page.Errors) > 0 {
		log.Printf("Missing mentions: %d, incomplete views: %t, warnings: %d",
			page.MissingMentions, page.Truncated.Collections, len(page.Errors))
	}
	snapshot, err := page.RenderSnapshot()
	if err != nil {
		log.Fatal(err)
	}
	input := notion.InputForSnapshot(snapshot)
	input.ShowRowProperties = true
	body, err := notion.RenderPageContext(ctx, input)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(body)
}
```

Rendering defaults to 32 MiB of record-map JSON, 50,000 blocks and 16 MiB
of HTML. Keep finite limits for untrusted data. Budget several hundred MiB
of memory per concurrent fetch or render. Respect retry hints when Notion
rate-limits a request.

## Differences from Notion

The output is a static view of one page. Changes require a new fetch.
The renderer supports text, lists, toggles, callouts, columns, media,
embeds, tables and database views. Interactive edits and automations
are unavailable. Unsupported blocks may appear as links or placeholders.

For grouped databases, the client asks Notion which rows belong to each
visible group. If a snapshot contains only a flat row list, the renderer
uses the v0.2.12 grouping rules.

Code is escaped and carries a `language-*` class for client-side highlighting.
Equations start as TeX. Remote embeds can still contact their providers in
the browser. Missing person records use a generic label. User records retain
only the ID and display name.

## Security

- Avoid credentials when fetching pages other people can edit. A page can
  reference any block or database readable by an authenticated client.
- Keep `UnsafeRenderNotionSignedURLs` off outside local debugging. Never
  publish or log temporary URLs, authentication cookies or raw snapshots.
- Validate download destinations, DNS answers and redirects. Bound time,
  size and concurrency. The [example downloader](examples/internal/assethttp/)
  restricts downloads to public HTTPS addresses and ignores proxy settings.
- Serve untrusted media on a separate origin with content-type checks and
  a restrictive content security policy. Account for inline style attributes
  used for column widths, cover positions and timelines. Set explicit policies
  for frames, images and scripts. Add access controls and request limits
  before exposing a server to other users.

See [security reporting](SECURITY.md) and [contributing](CONTRIBUTING.md).

## License and credits

[MIT](LICENSE). Some test cases and fixtures come from
[react-notion-x](https://github.com/NotionX/react-notion-x).
See the [third-party notices](THIRD_PARTY_NOTICES.md).
