# Examples

Runnable programs that show the full library flow end to end: fetch a public
Notion page, download its assets, and render sanitized HTML.

All three reach out to Notion's internal web API, so they need network access and a
**public** Notion page URL. Run the commands from the repository root. They are demonstrations, not production code.

The examples set `AllowMissingMentions` so a private inline target can be
absent while missing page content still stops the fetch. They also set
`LinkChildDatabases`, since each example maps child pages to their own URLs.
The starter shows visible database properties on row pages.

## `cli` — render a page to a file

Renders a page to a directory (`index.html` + `assets/` +
`notion.css` + `notion.js`).

```sh
go run ./examples/cli \
  -url "https://www.notion.so/Example-1ad6e61cf82480c9a6c4d251043457d3" \
  -out ./out
```

Open `out/index.html` in a browser. Flags: `-url` (required), `-out` (default
`out`), `-css` (stylesheet to copy alongside the HTML; defaults to the embedded
`notion.StyleCSS()`, pass `none` to skip), `-js` (script to copy alongside the
HTML; default `examples/notion.js`), `-max-assets`. Page aliases and database
rows link to their public Notion destinations because a single-page export does
not fetch each linked page recursively.

## `server` — render pages over HTTP

Starts a small HTTP server that fetches, renders, and serves pages on demand,
proxying their assets from memory under `/assets/` — the caller-controlled
asset-serving pattern the library expects. It serves only detected image, audio,
and video bytes inline; other files are sent as downloads.

```sh
go run ./examples/server -js examples/notion.js
```

Open <http://localhost:8080/> and paste a public Notion page URL. The
stylesheet served at `/notion.css` defaults to the embedded `notion.StyleCSS()`;
pass `-css <path>` to serve a custom file, or `-css none` to skip it. Page
aliases, mentions, and database rows use the internal `/render?id=<page-id>`
route, so they remain navigable inside the demo. Both servers accept
connections from this computer only; pass `-addr :8080` to open them to the
network, for example inside a container.

## `fullapp` — starter app

Starts a local reader with a single URL field and a responsive page layout.
It serves the renderer stylesheet from `notion.StyleCSS()`, embeds its own app
chrome CSS and the sample interaction JS with `go:embed`, loads KaTeX CSS/JS
from a pinned CDN URL for equation hydration, and stores downloaded Notion
assets on disk before re-serving them under `/assets/`.

```sh
go run ./examples/fullapp
```

Open <http://localhost:8080/> and paste a public Notion page URL. Flags:
`-addr`, `-asset-dir` (default: a temporary directory), `-max-assets`, and
`-max-total-bytes` (asset bytes downloaded per render).
The app downloads up to four distinct files at a time. It checks the total
budget before starting each batch. The last file can cross the limit by up to
the per-file cap of 64 MiB. Both servers reserve 20 seconds of the 120-second
write timeout for rendering and sending the page. All examples show warnings
for partial pages, missing database rows and failed downloads.

Linked pages and database rows continue through the app's internal
`/render?id=<page-id>` route.

## Notes

- **Signed asset URLs are short-lived.** Each `AssetSnapshot.SignedURL` must be
  downloaded immediately and re-served from your own storage; never put a signed
  Notion URL in public HTML. The runnable examples download assets and rewrite
  `RenderInput.AssetURLs` to local URLs accordingly.
- **Serving assets.** Both servers detect media from the response bytes. SVG
  icons use `image/svg+xml` with a sandboxed content security policy that
  blocks scripts and external resources. HTML and other non-media files are
  attachments. Use a dedicated asset origin, cache limits and eviction in
  production. The CLI writes files directly. Keep its output local unless
  your web server enforces equivalent restrictions.
- **Persisting snapshots?** Call `notion.ScrubSnapshotForStorage` first to strip
  ephemeral signed URLs before writing a snapshot to durable storage. The
  examples render immediately, so they skip this step.
- **Styling.** The canonical stylesheet for the `notion-*` classes the renderer
  emits ships inside the library: `notion.StyleCSS()`. It is self-contained
  (system fonts, no external imports); load webfonts yourself and override
  `--font-sans` / `--font-mono` if you want them. All three examples use it by
  default.
- **Interactions.** [`notion.js`](notion.js) is a sample script for the
  renderer's `data-*` hooks. It enables tabs, multi-view database tabs,
  image lightboxes, code-copy buttons, and optional KaTeX hydration.
- **Code highlighting** is left to the client: code blocks carry
  `class="language-…"` for a highlighter such as Prism.js or your own CSS.
