// Package notionapi is a low-level client for Notion's private (unofficial) web
// API. Requests are anonymous unless the caller supplies credentials.
// The client speaks the loadPageChunk,
// queryCollection, syncRecordValuesMain, and getSignedFileUrls endpoints that
// back app.notion.com, returning the raw record maps Notion's own frontend
// consumes.
//
// Construct a Client with New and tune it through the With* options
// (WithAuthToken, WithActiveUser, WithUserTimeZone, WithHTTPClient,
// WithAPIBaseURL, WithMaxResponseBytes). The zero value is usable with defaults,
// but New is preferred. A Client is safe for concurrent use.
//
// GetPage is the high-level entry point: it drives the lower-level calls to
// assemble a record map for a page. Set FetchMissingBlocks, FetchCollections
// and SignFileURLs to go beyond the default first chunk. The lower-level methods —
// GetPageRaw, GetCollectionData, GetBlocks, GetSignedFileURLs, AddSignedURLs,
// and the generic Fetch — are exposed for callers that need direct control over
// individual endpoints. PageWarnings records skipped loads. MissingBlockIDs
// reports missing content and inline references separately.
//
// Failed requests return an *HTTPError carrying the upstream status code, an
// error code (such as ErrorCodeMaxResponseBytesExceeded when a response exceeds
// the configured byte cap), and a Retry-After hint; RetryAfterToMS parses that
// hint into a backoff duration. Read methods retry transient transport
// failures, HTTP 408 and server errors once. They retry a 429 once when
// Notion suggests a positive delay of at most five seconds that fits the
// deadline. Fetch itself never retries.
//
// This package is the transport layer the rest of the module builds on. Most
// callers that just want a renderable page snapshot should use package ingest,
// which wraps a Client with normalization, repair, asset discovery, and limits;
// reach for notionapi directly when you need raw endpoint access or want to
// supply a custom client to ingest.FetchOptions.
//
// The design follows notion-client from react-notion-x. Its MIT license and
// attribution are in THIRD_PARTY_NOTICES.md.
//
// This is not Notion's official REST API at api.notion.com. It calls internal
// endpoints under app.notion.com/api/v3, which are undocumented and may change or
// stop working without notice. Review Notion's terms before relying on it.
package notionapi
