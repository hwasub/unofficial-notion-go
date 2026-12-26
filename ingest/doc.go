// Package ingest takes a snapshot of a single public Notion page. It fetches
// the page's record map through a PageClient, repairs incomplete collection
// queries, normalizes and scrubs the raw record map into a stable
// NormalizedRecordMap, and discovers the page's Notion-hosted assets. The
// result is a self-contained Snapshot suitable for caching or rendering.
//
// Behaviour is bounded by RequestLimits (asset/block ceilings, a bound on
// missing blocks, timeout, a response-size cap, and a per-page budget of 1,000
// requests and of the memory that 16 maximum-size responses take once
// decoded), which are derived from DefaultLimits plus per-request overrides.
// Limits and defaults can be seeded from the environment via
// DefaultLimitsFromEnv. Upstream and validation failures are surfaced as an
// HTTPError carrying an HTTP status code and a stable machine-readable code.
package ingest
