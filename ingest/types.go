package ingest

// SnapshotSchemaVersion is the current JSON wire format emitted by
// FetchSnapshot. The notion package exposes the same constant for transported
// snapshot validation.
const SnapshotSchemaVersion = 1

// FetchRequest carries overrides applied by Fetch and RequestLimitsForRequest.
// FetchSnapshot reads only PageID and URL. Either must resolve to a valid
// page ID. A zero value for a limit field means "use the default".
type FetchRequest struct {
	PageID            string `json:"page_id,omitempty"`
	URL               string `json:"url,omitempty"`
	MaxAssets         int    `json:"max_assets,omitempty"`
	MaxBlocks         int    `json:"max_blocks,omitempty"`
	MaxCollectionRows int    `json:"max_collection_rows,omitempty"` // maximum rows per reducer, default 999
	MaxMissingBlocks  int    `json:"max_missing_blocks,omitempty"`
	TimeoutMS         int    `json:"timeout_ms,omitempty"`
}

// DefaultLimits holds the server-wide ingest limits and the hard ceilings that
// per-request overrides are clamped to. The zero struct selects StandardLimits.
type DefaultLimits struct {
	HardMaxAssets    int // upper bound a request may raise MaxAssets to
	HardMaxBlocks    int // upper bound a request may raise MaxBlocks to
	MaxAssets        int // default maximum assets returned per snapshot
	MaxBlocks        int // default maximum blocks allowed before failing
	TimeoutMS        int // default page-fetch timeout in milliseconds
	MaxResponseBytes int // maximum accepted Notion response size in bytes
}

// RequestLimits takes precedence over all FetchRequest limits in FetchSnapshot.
// Build them with RequestLimitsForRequest and DefaultLimitsFromEnv; zero
// fields of a literal value fall back to the built-in defaults noted below.
type RequestLimits struct {
	MaxAssets         int // maximum assets returned in the snapshot; 0 returns none
	MaxBlocks         int // maximum blocks allowed before the fetch fails; 0 selects 5000
	MaxCollectionRows int // per reducer, default 999, capped by MaxBlocks
	MaxMissingBlocks  int // referenced blocks Notion may omit before the fetch fails; 0 requires all content and, unless AllowMissingMentions is set, all mentions
	TimeoutMS         int // page-fetch timeout in milliseconds, clamped to 1-300 s; 0 selects 60 s
	MaxResponseBytes  int // maximum size of one Notion response in bytes; 0 selects 15 MiB. The decoded responses of one page may take 16 times this in memory, at least 128 MiB
}

// Snapshot is the self-contained result of fetching and normalizing a single
// public Notion page, including its normalized record map, discovered assets,
// any non-fatal errors, and flags indicating whether limits truncated output.
//
// The notion package exposes a wire-compatible mirror, notion.Snapshot, for
// callers that decode stored or transported snapshot JSON and only render; that
// type carries RecordMap as a raw json.RawMessage instead of a
// NormalizedRecordMap.
type Snapshot struct {
	SchemaVersion int             `json:"schema_version"` // snapshot format version
	FetchedAt     string          `json:"fetched_at"`     // RFC3339Nano UTC timestamp of the fetch
	RootPageID    string          `json:"root_page_id"`   // normalized ID of the fetched page
	SourceURL     string          `json:"source_url"`     // original request URL, if any
	Limits        SnapshotLimits  `json:"limits"`         // limits in effect for this snapshot
	Page          PageSnapshot    `json:"page"`           // the fetched page and its record map
	Assets        []AssetSnapshot `json:"assets"`         // discovered assets, capped at MaxAssets
	Errors        []SnapshotError `json:"errors"`         // non-fatal errors encountered during the fetch
	Truncated     SnapshotFlags   `json:"truncated"`      // whether assets or blocks were truncated

	// MissingBlocks counts the referenced blocks Notion did not return. With
	// AllowMissingMentions, only missing content counts toward MaxMissingBlocks.
	// Missing page content is also reported in Errors. Missing targets of
	// inline page mentions are only counted here.
	MissingBlocks        int `json:"missing_blocks,omitempty"`
	MissingContentBlocks int `json:"missing_content_blocks,omitempty"`
	MissingMentions      int `json:"missing_mentions,omitempty"`
	// DeniedContentBlocks counts explicitly denied page content, excluding
	// references reached only through inline mentions.
	DeniedContentBlocks int `json:"denied_content_blocks,omitempty"`
}

// SnapshotLimits records the asset and block limits that applied when a
// Snapshot was produced.
type SnapshotLimits struct {
	MaxAssets int `json:"max_assets"`
	MaxBlocks int `json:"max_blocks"`
}

// SnapshotFlags reports whether output was truncated because a limit dropped
// content. Assets is set when MaxAssets left out a file; further references to
// a listed file may be missing without it. FetchSnapshot fails rather than
// returning a partial block set when MaxBlocks is exceeded. Collections is set
// when collection-query repair gave up (call or pass budget exhausted, a view
// failed to repair, or a reducer reached its row limit), so some database views
// may be missing rows.
type SnapshotFlags struct {
	Assets      bool `json:"assets"`
	Blocks      bool `json:"blocks"`
	Collections bool `json:"collections"`
}

// SnapshotError describes a non-fatal problem encountered while building a
// Snapshot, such as a failure to sign asset URLs. It identifies the affected
// page and carries a human-readable message.
type SnapshotError struct {
	PageID  string `json:"page_id"`
	Message string `json:"message"`
}

// PageSnapshot is the fetched page itself: its ID, plain-text title, the
// normalized record map of its blocks, and the total number of assets
// discovered on the page (which may exceed the number returned in the Snapshot
// when limits truncate the list).
type PageSnapshot struct {
	PageID     string              `json:"page_id"`
	Title      string              `json:"title"`
	RecordMap  NormalizedRecordMap `json:"record_map"`
	AssetCount int                 `json:"asset_count"`
}

// AssetSnapshot describes a single Notion-hosted asset discovered on a page,
// such as an image, file, page cover or icon, or custom emoji.
type AssetSnapshot struct {
	BlockID   string `json:"block_id"`   // ID of the owning block, with a role suffix for icons/covers
	PageID    string `json:"page_id"`    // normalized ID of the page the asset belongs to
	Type      string `json:"type"`       // block type or "custom_emoji"
	Source    string `json:"source"`     // stable asset identity: a Notion URL without credentials, or "attachment:<id>:<name>"
	SignedURL string `json:"signed_url"` // URL to download now: signed, or the image proxy when no signed URL is usable
	Filename  string `json:"filename"`   // file name derived from the asset URL
}

// NormalizedRecordMap is the scrubbed, stably-keyed form of a Notion record
// map. Records are keyed by normalized block ID, sensitive and volatile fields
// are removed (see Scrub), and collection queries are repaired in place. It is
// the canonical record map carried inside a PageSnapshot.
type NormalizedRecordMap struct {
	Block            map[string]map[string]any `json:"block"`                 // blocks keyed by normalized ID
	Collection       map[string]map[string]any `json:"collection"`            // collections keyed by normalized ID
	CollectionView   map[string]map[string]any `json:"collection_view"`       // collection views keyed by normalized ID
	CollectionQuery  any                       `json:"collection_query"`      // repaired query results, keyed by collection then view ID
	Automation       map[string]map[string]any `json:"automation"`            // automations keyed by normalized ID
	AutomationAction map[string]map[string]any `json:"automation_action"`     // automation actions keyed by normalized ID
	CustomEmojis     map[string]string         `json:"custom_emojis"`         // custom emoji URLs keyed by emoji ID
	NotionUser       map[string]map[string]any `json:"notion_user,omitempty"` // referenced users reduced to id and display name
	SignedURLs       map[string]string         `json:"signed_urls"`           // signed asset URLs keyed by block or source key
}
