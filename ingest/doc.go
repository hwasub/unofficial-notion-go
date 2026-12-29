// Package ingest takes a snapshot of a single public Notion page. It fetches
// the page's record map through a PageClient, repairs incomplete collection
// queries, normalizes and scrubs the raw record map into a stable
// NormalizedRecordMap, and discovers the page's Notion-hosted assets. The
// result includes temporary download URLs. Download assets, convert with
// Snapshot.RenderSnapshot and call notion.ScrubSnapshotForStorage before
// caching a snapshot.
//
// Behaviour is bounded by RequestLimits (asset/block ceilings, a bound on
// missing blocks, timeout, a response-size cap, and a per-page budget of 1,000
// requests and of the memory that 16 maximum-size responses take once
// decoded), which are derived from DefaultLimits plus per-request overrides.
// Limits and defaults can be seeded from the environment via
// DefaultLimitsFromEnv or DefaultLimitsFromEnvChecked. Upstream and validation failures are surfaced as an
// HTTPError carrying an HTTP status code and a stable machine-readable code.
//
// # Missing content and mentions
//
// A missing_blocks error means Notion omitted referenced records. Check
// that the page and its children are public. To accept private inline
// mentions while requiring the full page body, set FetchOptions.AllowMissingMentions.
// Inspect Snapshot.MissingMentions for the count. To accept missing content
// as well, set RequestLimits.MaxMissingBlocks (at most 100). An omitted child
// can hide a whole subtree. Check MissingContentBlocks before publishing.
//
// # Database rows
//
// MaxCollectionRows defaults to 999 per reducer. For a larger database set
// RequestLimits.MaxCollectionRows, or set FetchRequest.MaxCollectionRows and
// pass the request through RequestLimitsForRequest. MaxBlocks and the page
// timeout still apply. Inspect Snapshot.Truncated.Collections and Snapshot.Errors
// to detect an incomplete view. FetchOptions.LinkChildDatabases skips
// queries for full-page child databases that will be rendered as links.
package ingest
