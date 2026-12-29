package notionapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
	"github.com/hwasub/unofficial-notion-go/internal/jsonsize"
	"github.com/hwasub/unofficial-notion-go/internal/notionasset"
	"github.com/hwasub/unofficial-notion-go/internal/notionid"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// defaultMaxResponseBytes caps how many bytes Fetch will read from a single
// Notion response body. It guards against unbounded memory growth from a
// malicious or malfunctioning upstream.
const defaultMaxResponseBytes = 15 << 20

// maxErrorMessageBytes bounds how much of an upstream error body is retained in
// an HTTPError.Message, so a large non-JSON error response cannot bloat the
// returned error (and any logs that include it).
const maxErrorMessageBytes = 4 << 10

// maxErrorBodyBytes is the largest error body that is decoded for its message.
const maxErrorBodyBytes = 64 << 10

// truncateErrorMessage bounds an upstream error message to maxErrorMessageBytes,
// trimming any partial trailing UTF-8 rune introduced by the cut.
func truncateErrorMessage(message string) string {
	if len(message) <= maxErrorMessageBytes {
		return message
	}
	return strings.ToValidUTF8(message[:maxErrorMessageBytes], "") + "…(truncated)"
}

// Structural limits Fetch enforces on decoded responses. Real Notion record
// maps nest well under 30 levels and the largest arrays (blockIds) stay far
// below the hard block caps, so these bounds only reject hostile or corrupt
// payloads before they reach recursive consumers downstream.
const (
	maxDecodedDepth    = jsonsize.MaxDepth
	maxDecodedArrayLen = 100_000
)

// rejectRedirects refuses to follow any redirect. Fetch surfaces the 3xx
// response as an *HTTPError instead, so the token_v2 cookie is never re-sent
// to a redirect target. Notion's /api/v3 POST endpoints do not legitimately
// redirect.
func rejectRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// defaultHTTPClient is shared by every Client without WithHTTPClient, so that
// they reuse connections. A client of its own for each fetch would leave its
// idle connections open until they time out.
var defaultHTTPClient = sync.OnceValue(func() *http.Client { return newDefaultHTTPClient(http.DefaultTransport) })

func newDefaultHTTPClient(base http.RoundTripper) *http.Client {
	var transport *http.Transport
	if shared, ok := base.(*http.Transport); ok {
		transport = shared.Clone()
	} else {
		// The application replaced http.DefaultTransport, for tracing perhaps.
		transport = &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	return &http.Client{Timeout: 60 * time.Second, Transport: transport, CheckRedirect: rejectRedirects}
}

// Client talks to the private Notion API. Construct it with New; the zero value
// is usable but New is preferred because it installs sane defaults. All fields
// are private: configure the client through the With* Option functions.
type Client struct {
	apiBaseURL       string
	authToken        string
	activeUser       string
	userTimeZone     string
	httpClient       *http.Client
	maxResponseBytes int64
	retryDelay       time.Duration
}

// Option configures a Client. Pass any number of options to New.
type Option func(*Client)

// WithAPIBaseURL sets the Notion API base URL (default
// "https://app.notion.com/api/v3"). A trailing "/" is trimmed.
func WithAPIBaseURL(value string) Option {
	return func(c *Client) { c.apiBaseURL = value }
}

func validateAPIBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("notionapi: API base URL must be an absolute origin/path without credentials, query, or fragment")
	}
	if strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return fmt.Errorf("notionapi: API base URL must use HTTPS")
	}
	host := strings.TrimSpace(u.Hostname())
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("notionapi: plaintext HTTP API base URL is allowed only for loopback testing")
	}
	return nil
}

// WithAuthToken sets the token_v2 cookie value used to authenticate requests.
// Do not use it for pages that people you do not trust can edit: a page can
// name any block, page or database, and the client loads whatever the token
// can read.
func WithAuthToken(value string) Option {
	return func(c *Client) { c.authToken = value }
}

// WithActiveUser sets the x-notion-active-user-header value.
func WithActiveUser(value string) Option {
	return func(c *Client) { c.activeUser = value }
}

// WithUserTimeZone sets the default user time zone used for collection queries
// (default "America/New_York").
func WithUserTimeZone(value string) Option {
	return func(c *Client) { c.userTimeZone = value }
}

// WithHTTPClient overrides the *http.Client used for requests. A nil value is
// ignored, leaving the default client in place. Fetch always overrides the
// redirect policy on a per-call copy so the token_v2 cookie is never re-sent to
// a redirect target.
func WithHTTPClient(value *http.Client) Option {
	return func(c *Client) {
		if value != nil {
			c.httpClient = value
		}
	}
}

// WithMaxResponseBytes caps how many bytes are read from a single response body
// before Fetch returns an error. Non-positive values fall back to
// defaultMaxResponseBytes.
func WithMaxResponseBytes(value int64) Option {
	return func(c *Client) { c.maxResponseBytes = value }
}

// PageOptions controls how GetPage assembles a page's record map. The zero value
// is valid: GetPage fills in sensible defaults for the numeric fields and treats
// the boolean fields as opt-in steps.
type PageOptions struct {
	// LinkChildDatabases fetches only the title and icon of nested full-page databases.
	LinkChildDatabases bool
	// Warnings receives nonfatal errors loading referenced records. Use a
	// separate destination per call when fetching pages concurrently.
	Warnings *PageWarnings

	// ReferenceRootID restricts LoadReferencedRecords to a single page and its rows.
	// GetPage always uses the requested page.
	ReferenceRootID string

	Concurrency             int  // maximum concurrent upstream requests (defaults to 3)
	FetchMissingBlocks      bool // load every content block, plus the collection, view, and user records they refer to
	FetchCollections        bool // resolve collection (database) data, including page-content card covers
	SignFileURLs            bool // resolve signed download URLs for file-bearing blocks
	ChunkLimit              int  // blocks requested per loadPageChunk call (defaults to 100)
	ChunkNumber             int  // starting chunk index for the initial loadPageChunk call
	ThrowOnCollectionErrors bool // return on the first collection or referenced-record error instead of skipping it
	CollectionReducerLimit  int  // maximum rows requested per collection reducer (defaults to 999)
	// Deprecated: FetchRelationPages has no effect. FetchMissingBlocks
	// follows direct page mentions without expanding their relations.
	FetchRelationPages bool
	// AllowMissingMentions excludes mention-only gaps from MaxMissingBlocks.
	// MissingBlockIDs still reports them. The default is strict.
	AllowMissingMentions bool
	MaxBlocks            int // optional maximum block records allowed while assembling the page
	MaxMissingBlocks     int // referenced blocks FetchMissingBlocks may leave unloaded before GetPage fails; 0 requires all counted references

	// UserTimeZone is the IANA time zone that database filters such as "today"
	// use. It defaults to the client's zone.
	UserTimeZone string
}

// PageWarnings describes record loads skipped by a lenient fetch.
type PageWarnings struct {
	Collections []error // failed queries, denied access or missing schema, view and row loads
	Optional    []error // users, custom emoji and card images
}

// CollectionOptions controls a single GetCollectionData query. The zero value is
// valid: GetCollectionData fills in defaults for Limit and UserTimeZone and
// requests content covers only for views that display them.
type CollectionOptions struct {
	Limit            int    // maximum rows requested per reducer (defaults to 999)
	SearchQuery      string // optional full-text search applied to the collection
	UserTimeZone     string // IANA time zone for date filters (defaults to the client's zone)
	LoadContentCover bool   // explicitly request row content even when the view does not need it
	SpaceID          string // workspace ID sent via the x-notion-space-id header
}

// SignedURLRequest names a single file URL to sign together with the record that
// grants access to it. GetSignedFileURLs takes a slice of these.
type SignedURLRequest struct {
	PermissionRecord PermissionRecord `json:"permissionRecord"` // record whose permissions authorize the file
	URL              string           `json:"url"`              // raw (unsigned) file URL to resolve
}

// PermissionRecord identifies the Notion record that authorizes access to a file,
// usually the block that embeds it.
type PermissionRecord struct {
	Table string `json:"table"` // record table, typically "block"
	ID    string `json:"id"`    // record ID within the table
}

// SignedURLResponse holds the signed download URLs returned by GetSignedFileURLs,
// in the same order as the requests.
type SignedURLResponse struct {
	SignedURLs []string `json:"signedUrls"`
}

// New returns a Client with sane defaults, then applies opts in order. The
// resulting client is ready to use; defaults are guaranteed even if no options
// are supplied.
func New(opts ...Option) *Client {
	c := &Client{
		apiBaseURL:       "https://app.notion.com/api/v3",
		userTimeZone:     "America/New_York",
		httpClient:       defaultHTTPClient(),
		maxResponseBytes: defaultMaxResponseBytes,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.apiBaseURL = strings.TrimRight(c.apiBaseURL, "/")
	return c
}

// normalized returns a copy of c with any zero-value field filled in, so that a
// manually constructed, zero-value, or nil Client behaves like one returned by
// New. It never mutates the receiver, keeping a shared *Client safe for
// concurrent use. Each request method calls it and operates on the result.
func (c *Client) normalized() *Client {
	if c == nil {
		return New()
	}
	out := *c
	if strings.TrimSpace(out.apiBaseURL) == "" {
		out.apiBaseURL = "https://app.notion.com/api/v3"
	}
	out.apiBaseURL = strings.TrimRight(out.apiBaseURL, "/")
	if strings.TrimSpace(out.userTimeZone) == "" {
		out.userTimeZone = "America/New_York"
	}
	if out.httpClient == nil {
		out.httpClient = defaultHTTPClient()
	}
	if out.maxResponseBytes <= 0 {
		out.maxResponseBytes = defaultMaxResponseBytes
	}
	if out.retryDelay <= 0 {
		out.retryDelay = defaultRetryDelay
	}
	return &out
}

// GetPage returns only the first page chunk with zero options. It calls
// GetPageRaw for the initial chunk, then, according to opts, pages through any
// missing content blocks, resolves embedded collection data, and signs file
// URLs. The returned map always contains the "block", "collection",
// "collection_view", "notion_user", "collection_query", and "signed_urls" keys.
// It returns an error if the page is not found or any required upstream call
// fails. A page that takes more than 1,000 requests, or whose responses take
// more memory once decoded than 16 responses of the maximum size (at least
// 128 MiB), fails with ErrorCodeMaxResponseBytesExceeded.
func (c *Client) GetPage(ctx context.Context, pageID string, opts PageOptions) (map[string]any, error) {
	c = c.normalized()
	ctx = fetchbudget.With(ctx, c.maxResponseBytes)
	rootPageID := notionid.ParsePageID(pageID)
	if rootPageID == "" {
		rootPageID = pageID
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 3
	}
	if opts.ChunkLimit <= 0 {
		opts.ChunkLimit = 100
	}
	if opts.CollectionReducerLimit <= 0 {
		opts.CollectionReducerLimit = 999
	}
	page, err := c.GetPageRaw(ctx, pageID, opts.ChunkLimit, opts.ChunkNumber)
	var upstream *HTTPError
	if errors.As(err, &upstream) && upstream.StatusCode == http.StatusBadRequest && upstream.Code == "" {
		// Notion rejects the ID of a page it does not know. Its own text stays
		// visible in case it ever rejects the request for another reason.
		notFound := pageNotFoundError(rootPageID)
		notFound.Message += " (Notion answered: " + upstream.Message + ")"
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	recordMap := notionrecordmap.AsMap(page["recordMap"])
	if notionrecordmap.AsMap(recordMap["block"]) == nil {
		return nil, pageNotFoundError(rootPageID)
	}
	notionrecordmap.EnsureMap(recordMap, "collection")
	notionrecordmap.EnsureMap(recordMap, "collection_view")
	notionrecordmap.EnsureMap(recordMap, "notion_user")
	recordMap["collection_query"] = map[string]any{}
	recordMap["signed_urls"] = map[string]any{}
	if opts.LinkChildDatabases {
		notionrecordmap.LinkChildDatabases(recordMap, rootPageID, opts.MaxBlocks > 0 && len(notionrecordmap.AsMap(recordMap["block"])) > opts.MaxBlocks)
	}
	if err := enforceMaxBlocks(recordMap, opts.MaxBlocks); err != nil {
		return nil, err
	}

	contentRootID := recordMapBlockKey(notionrecordmap.AsMap(recordMap["block"]), rootPageID)
	if contentRootID == "" {
		contentRootID = rootPageID
	}
	pageBlocks := notionrecordmap.WalkPage(recordMap, contentRootID)
	if opts.FetchMissingBlocks {
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			blocks := notionrecordmap.AsMap(recordMap["block"])
			loaded := newRecordKeyIndex(blocks)
			pending := []string{}
			for _, id := range pageBlocks.All {
				if !loaded.has(id) {
					pending = append(pending, id)
				}
			}
			if len(pending) == 0 {
				break
			}
			if opts.MaxBlocks > 0 && len(blocks)+len(pending) > opts.MaxBlocks {
				return nil, maxBlocksExceededError(opts.MaxBlocks)
			}
			before := len(blocks)
			batches := slices.Collect(slices.Chunk(pending, opts.ChunkLimit))
			for group := range slices.Chunk(batches, opts.Concurrency) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				answers, err := c.getBlockBatches(ctx, group)
				if err != nil {
					return nil, err
				}
				for _, answer := range answers {
					newBlocks := notionrecordmap.AsMap(answer["block"])
					if err := enforceMapMergeMaxBlocks(blocks, newBlocks, opts.MaxBlocks); err != nil {
						return nil, err
					}
					mergeMap(blocks, newBlocks)
					if emojis := notionrecordmap.AsMap(answer["custom_emoji"]); len(emojis) > 0 {
						mergeMap(notionrecordmap.EnsureMap(recordMap, "custom_emoji"), emojis)
					}
				}
			}
			if len(blocks) == before {
				// The upstream returned none of the pending blocks (not found,
				// access revoked, or keyed differently). Returning a typed error
				// keeps callers from mistaking a partial record map for a complete
				// page snapshot; those that opt in through MaxMissingBlocks can
				// list the gaps with MissingBlockIDs.
				if !recordMapHasBlockID(blocks, rootPageID) {
					return nil, pageNotFoundError(rootPageID)
				}
				content, mentions := MissingBlockIDs(recordMap, contentRootID)
				missing := len(content)
				if !opts.AllowMissingMentions {
					missing += len(mentions)
				}
				if missing > opts.MaxMissingBlocks {
					return nil, missingBlocksError(missing)
				}
				break
			}
			// New blocks may reference further content; the traversal is only
			// recomputed here, after a merge actually changed the block table.
			if rootKey := recordMapBlockKey(blocks, rootPageID); rootKey != "" {
				contentRootID = rootKey
			}
			pageBlocks = notionrecordmap.WalkPage(recordMap, contentRootID)
		}
	}
	if !recordMapHasBlockID(notionrecordmap.AsMap(recordMap["block"]), rootPageID) {
		return nil, pageNotFoundError(rootPageID)
	}

	if opts.LinkChildDatabases && opts.FetchMissingBlocks {
		notionrecordmap.LinkChildDatabases(recordMap, contentRootID, false)
	}
	syncReferences := opts.FetchMissingBlocks || opts.FetchCollections
	if syncReferences {
		if err := supplementalError(ctx, c.syncCollectionRecords(ctx, recordMap, pageBlocks.Content, opts.ChunkLimit, contentRootID), opts); err != nil {
			return nil, err
		}
	}

	if opts.LinkChildDatabases {
		notionrecordmap.LinkChildDatabases(recordMap, contentRootID, false)
	}
	if opts.FetchCollections {
		// Merge group by group: a page may show many views, and their answers
		// repeat the rows they share.
		for instances := range slices.Chunk(collectionInstances(recordMap, pageBlocks.Content, opts.Warnings), 4*opts.Concurrency) {
			for _, result := range c.fetchCollections(ctx, instances, opts) {
				if result.Err != nil {
					failure := &notionrecordmap.QueryFailure{CollectionID: result.Instance.CollectionID, ViewID: result.Instance.ViewID, Err: result.Err}
					if err := supplementalError(ctx, failure, opts); err != nil {
						return nil, err
					}
					if result.Data == nil {
						continue
					}
				}
				sourceRecordMap := notionrecordmap.AsMap(result.Data["recordMap"])
				if err := enforceRecordMapMergeMaxBlocks(recordMap, sourceRecordMap, opts.MaxBlocks); err != nil {
					return nil, err
				}
				notionrecordmap.MergeRecordMap(recordMap, sourceRecordMap)
				resultMap := notionrecordmap.AsMap(result.Data["result"])
				reducerResults := resultMap["reducerResults"]
				if reducerResults != nil {
					collectionQuery := notionrecordmap.EnsureMap(recordMap, "collection_query")
					byCollection := notionrecordmap.AsMap(collectionQuery[result.Instance.CollectionID])
					if byCollection == nil {
						byCollection = map[string]any{}
						collectionQuery[result.Instance.CollectionID] = byCollection
					}
					byCollection[result.Instance.ViewID] = reducerResults
				}
			}
		}
		notionrecordmap.DropDeniedQueries(recordMap)
		if err := supplementalError(ctx, c.syncCollectionRows(ctx, recordMap, opts), opts); err != nil {
			return nil, err
		}
		if err := optionalError(c.syncPageContentCovers(ctx, recordMap, opts.ChunkLimit, opts.MaxBlocks), opts); err != nil {
			return nil, err
		}
	}

	if opts.LinkChildDatabases {
		notionrecordmap.LinkChildDatabases(recordMap, contentRootID, true)
	}
	if syncReferences || opts.SignFileURLs {
		assets, ids := notionrecordmap.PageAssets(recordMap, contentRootID)
		notionrecordmap.DropHiddenRows(recordMap, ids)
		if syncReferences {
			if err := optionalError(c.syncEmojis(ctx, recordMap, assets, opts.ChunkLimit), opts); err != nil {
				return nil, err
			}
			if err := optionalError(c.syncReferencedUsers(ctx, assets, opts.ChunkLimit), opts); err != nil {
				return nil, err
			}
		}

		if opts.SignFileURLs {
			if err := c.AddSignedURLs(ctx, assets, ids); err != nil {
				return nil, err
			}
			recordMap["signed_urls"] = assets["signed_urls"]
		}
	}
	notionrecordmap.RedactDenied(recordMap)
	return recordMap, nil
}

// MissingBlockIDs returns the IDs of blocks that the page identified by pageID
// refers to but recordMap does not hold, in traversal order. Explicit denials
// are complete responses and are left out. content lists page
// content: child blocks, link-to-page targets, and synced block sources.
// mentions lists targets that only inline page mentions refer to; the page reads
// complete without them. Both are empty when the root block itself is absent.
func MissingBlockIDs(recordMap map[string]any, pageID string) (content []string, mentions []string) {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	loaded := newRecordKeyIndex(blocks)
	rootKey := loaded.key(pageID)
	if rootKey == "" {
		return nil, nil
	}
	page := notionrecordmap.WalkPage(recordMap, rootKey)
	structural := map[string]struct{}{}
	for _, id := range page.Content {
		structural[id] = struct{}{}
	}
	for _, id := range page.All {
		if loaded.has(id) {
			continue
		}
		if _, ok := structural[id]; ok {
			content = append(content, id)
		} else {
			mentions = append(mentions, id)
		}
	}
	return content, mentions
}

func requiredCollectionError(ctx context.Context, err error, opts PageOptions) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var upstream *HTTPError
	if opts.ThrowOnCollectionErrors || fetchbudget.From(ctx).Exhausted() || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.As(err, &upstream) && (upstream.StatusCode == http.StatusTooManyRequests || upstream.Code == ErrorCodeMaxBlocksExceeded) {
		return err
	}
	return nil
}

func supplementalError(ctx context.Context, err error, opts PageOptions) error {
	if fatal := requiredCollectionError(ctx, err, opts); fatal != nil {
		return fatal
	}
	if err != nil && opts.Warnings != nil {
		opts.Warnings.Collections = append(opts.Warnings.Collections, err)
	}
	return nil
}

// optionalError is supplementalError for cosmetic records (card covers and
// user names): their failure, including a deadline reached while loading
// them, leaves the page without them rather than failing it, unless
// ThrowOnCollectionErrors is set.
func optionalError(err error, opts PageOptions) error {
	if err != nil {
		if opts.ThrowOnCollectionErrors {
			return err
		}
		if opts.Warnings != nil {
			opts.Warnings.Optional = append(opts.Warnings.Optional, err)
		}
	}
	return nil
}

// GetPageRaw fetches a single loadPageChunk for the given page and returns the
// raw decoded response, including its "recordMap" and cursor. chunkLimit bounds
// the number of blocks returned and chunkNumber selects the starting chunk. It
// returns an error if pageID cannot be parsed or the upstream call fails.
func (c *Client) GetPageRaw(ctx context.Context, pageID string, chunkLimit int, chunkNumber int) (map[string]any, error) {
	c = c.normalized()
	parsed := notionid.ParsePageID(pageID)
	if parsed == "" {
		return nil, &HTTPError{StatusCode: 400, Code: ErrorCodeInvalidPageID, Message: "invalid Notion page ID: supply a URL or page ID containing 32 hexadecimal digits"}
	}
	body := map[string]any{
		"pageId":          parsed,
		"limit":           chunkLimit,
		"chunkNumber":     chunkNumber,
		"cursor":          map[string]any{"stack": []any{}},
		"verticalColumns": false,
	}
	return c.fetchRead(ctx, "loadPageChunk", body, nil, nil)
}

// GetCollectionData queries a collection (database) through the queryCollection
// endpoint and returns the raw decoded response. collectionView is the view's
// record value; GetCollectionData inspects its type, format, and query2 fields to
// build the reducer that fetches results, applying any grouping (board columns or
// group-by) and filters defined by the view. Grouped rows use the existing
// results:<type>:<label> keys. Configured calculations use separate aggregation
// reducers unless a total could include hidden groups. opts tunes the row
// limit, search query, time zone, cover loading, and workspace ID. Above 999
// rows, the client requests larger prefixes while a reducer reports more rows,
// up to Limit. The final response may list more row IDs than records. GetPage
// loads those records separately. If a larger request fails, the last usable
// response can accompany the error.
func (c *Client) GetCollectionData(ctx context.Context, collectionID string, collectionViewID string, collectionView any, opts CollectionOptions) (map[string]any, error) {
	if notionrecordmap.AccessDenied(collectionView) {
		return nil, notionrecordmap.ErrDatabasePrivate
	}
	queryView, _ := ctx.Value(notionrecordmap.QueryViewKey{CollectionID: collectionID, ViewID: collectionViewID}).(map[string]any)
	instance := collectionInstance{CollectionID: collectionID, ViewID: collectionViewID, View: notionrecordmap.AsMap(collectionView), QueryView: queryView}
	return c.getCollectionData(ctx, instance, opts)
}

func (c *Client) getCollectionData(ctx context.Context, instance collectionInstance, opts CollectionOptions) (map[string]any, error) {
	c = c.normalized()
	if opts.Limit <= 0 {
		opts.Limit = 999
	}
	ctx = fetchbudget.With(ctx, c.maxResponseBytes)
	ceiling := opts.Limit
	opts.Limit = min(ceiling, 999)
	opts.SpaceID = notionrecordmap.FirstNonEmpty(opts.SpaceID, notionrecordmap.CollectionSpaceID(instance.View))
	view := instance.QueryView
	if view == nil {
		view = instance.View
	}
	grouping := notionrecordmap.ViewGrouping(view)
	independent := grouping != nil && opts.SpaceID != ""
	request := func() (map[string]any, map[string]any, error) {
		data, err := c.queryCollection(ctx, instance, opts, grouping, independent)
		results := notionrecordmap.AsMap(notionrecordmap.AsMap(data["result"])["reducerResults"])
		return data, results, err
	}

	data, results, err := request()
	corrected := false
	if independent && err == nil && instance.QueryView == nil {
		if typ := grouping.ResultType(results); typ != "" && typ != grouping.By["type"] {
			grouping.By = notionrecordmap.WithGroupType(grouping.By, typ)
			data, results, err = request()
			corrected = true
		}
	}

	if err != nil {
		upstream, _ := errors.AsType[*HTTPError](err)
		if !independent || upstream == nil || upstream.StatusCode != http.StatusBadRequest {
			return nil, err
		}
	}
	if independent && (err != nil || !storeGroupRows(results, grouping.ResultKey) || corrected && len(notionrecordmap.ReducerRowIDs(results)) == 0) {
		independent = false
		data, results, err = request()
		if err != nil {
			return nil, err
		}
		if corrected && !grouping.Answered(results) {
			return nil, missingGroupRowsError()
		}
	}

	for opts.Limit < ceiling && notionrecordmap.HasMoreRows(results) {
		opts.Limit += min(opts.Limit, ceiling-opts.Limit)
		next, rows, err := request()
		if err != nil {
			if fatal := requiredCollectionError(ctx, err, PageOptions{}); fatal != nil {
				return nil, fatal
			}
			return data, err
		}
		if independent && !storeGroupRows(rows, grouping.ResultKey) || !grouping.Answered(rows) {
			return data, missingGroupRowsError()
		}
		data, results = next, rows
	}
	return data, nil
}

func missingGroupRowsError() error {
	return &HTTPError{StatusCode: http.StatusBadGateway, Code: ErrorCodeMalformedResponse, Message: "missing collection row lists"}
}

func storeGroupRows(results map[string]any, key string) bool {
	index := notionrecordmap.AsMap(results[key])
	buckets := notionrecordmap.AsMap(index["blockResults"])
	groups := notionrecordmap.AsSlice(index["results"])
	if groups == nil {
		return false
	}
	for _, raw := range groups {
		group := notionrecordmap.ParseCollectionGroup(raw)
		if group.Hidden {
			continue
		}
		rows := notionrecordmap.AsMap(buckets[group.BucketKey()])
		if notionrecordmap.AsSlice(rows["blockIds"]) == nil {
			return false
		}
		rows["type"] = "results"
		results["results:"+group.Key] = rows
	}
	delete(index, "blockResults")
	delete(results, "collection_group_results")
	return true
}

func (c *Client) queryCollection(ctx context.Context, instance collectionInstance, opts CollectionOptions, grouping *notionrecordmap.CollectionGrouping, independent bool) (map[string]any, error) {
	collectionID, collectionViewID, view := instance.CollectionID, instance.ViewID, instance.View
	if opts.UserTimeZone == "" {
		opts.UserTimeZone = c.userTimeZone
	}
	opts.LoadContentCover = opts.LoadContentCover || notionrecordmap.PageContentCoverView(view)
	query2 := notionrecordmap.AsMap(view["query2"])

	reducers := map[string]any{}
	flat := grouping == nil
	if grouping != nil {
		by, groups := any(grouping.By), grouping.Groups
		if !independent {
			by, groups = notionrecordmap.LegacyGrouping(view)
			flat = len(groups) == 0
			opts.LoadContentCover = true
		}
		if by != nil {
			reducers = groupedReducers(grouping.ResultKey, by, groups, notionrecordmap.AsMap(query2["filter"]), opts, independent)
		}
	}
	if flat {
		reducers["collection_group_results"] = map[string]any{
			"type":             "results",
			"limit":            opts.Limit,
			"loadContentCover": opts.LoadContentCover,
		}
	}
	if independent || grouping == nil {
		addCalculationReducers(reducers, view, grouping)
	}
	loader := map[string]any{
		"type":         "reducer",
		"reducers":     reducers,
		"searchQuery":  opts.SearchQuery,
		"userTimeZone": opts.UserTimeZone,
	}
	mergeMap(loader, query2)
	loader["filter"] = collectionViewFilter(view, query2)
	loader["sort"] = collectionViewSorts(view, query2)

	headers := map[string]string{}
	if opts.SpaceID != "" {
		headers["x-notion-space-id"] = opts.SpaceID
	}
	source := map[string]any{"type": "collection", "id": collectionID}
	collectionView := map[string]any{"id": collectionViewID}
	if independent {
		source["spaceId"], collectionView["spaceId"] = opts.SpaceID, opts.SpaceID
	}
	query := url.Values{"src": []string{"initial_load"}}
	return c.fetchRead(ctx, "queryCollection", map[string]any{
		"collection":     map[string]any{"id": collectionID},
		"collectionView": collectionView,
		"source":         source,
		"loader":         loader,
	}, headers, query)
}

func groupedReducers(resultKey string, by any, listed []notionrecordmap.CollectionGroup, filter map[string]any, opts CollectionOptions, independent bool) map[string]any {
	countPrefix := "group_aggregation:"
	if resultKey == "board_columns" {
		countPrefix = "board:"
	}
	reducers := map[string]any{}
	groupSortPreference := make([]any, 0, len(listed))
	for _, group := range listed {
		value := map[string]any{}
		for _, key := range []string{"type", "value"} {
			if field, ok := group.Value[key]; ok {
				value[key] = field
			}
		}
		preference := map[string]any{"property": group.Property, "value": value}
		if group.Hidden {
			// Without this flag Notion reports the group as visible.
			preference["hidden"] = true
		}
		groupSortPreference = append(groupSortPreference, preference)
		if independent || group.Hidden {
			continue
		}
		filter := group.Filter()
		if filter == nil {
			continue
		}
		groupFilter := map[string]any{
			"operator": "and",
			"filters":  []any{map[string]any{"property": group.Property, "filter": filter}},
		}
		reducers[countPrefix+group.Key] = map[string]any{
			"type":        "aggregation",
			"aggregation": map[string]any{"aggregator": "count"},
			"filter":      groupFilter,
		}
		rows := map[string]any{
			"type":   "results",
			"limit":  opts.Limit,
			"filter": groupFilter,
		}
		reducers["results:"+group.Key] = rows
	}
	groups := map[string]any{
		"type":                "groups",
		"version":             "v2",
		"groupBy":             by,
		"groupSortPreference": groupSortPreference,
		"limit":               opts.Limit,
	}
	if independent {
		groups["blockResults"] = map[string]any{
			"type":             "independent",
			"defaultLimit":     opts.Limit,
			"loadContentCover": opts.LoadContentCover,
			"groupOverrides":   map[string]any{},
		}
	}
	if filter != nil {
		groups["filter"] = filter
	}
	reducers[resultKey] = groups
	return reducers
}

// GetBlocks fetches the current values of the given block IDs through the
// syncRecordValuesMain endpoint and returns the raw decoded response, whose
// "recordMap" contains the requested blocks. It returns an error if the upstream
// call fails.
func (c *Client) GetBlocks(ctx context.Context, blockIDs []string) (map[string]any, error) {
	c = c.normalized()
	requests := make([]any, 0, len(blockIDs))
	for _, id := range blockIDs {
		requests = append(requests, map[string]any{"table": "block", "id": id, "version": -1})
	}
	return c.fetchRead(ctx, "syncRecordValuesMain", map[string]any{"requests": requests}, nil, nil)
}

// getBlockBatches requests several batches of blocks at the same time and
// returns the record map of every batch, in the order of batches. The first request
// that fails cancels the others, and its error is returned.
func (c *Client) getBlockBatches(ctx context.Context, batches [][]string) ([]map[string]any, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make([]map[string]any, len(batches))
	var requests sync.WaitGroup
	var failure sync.Once
	var firstErr error
	for i, blockIDs := range batches {
		requests.Go(func() {
			answer, err := c.GetBlocks(ctx, blockIDs)
			if err != nil {
				failure.Do(func() {
					firstErr = err
					cancel()
				})
				return
			}
			answers[i] = notionrecordmap.AsMap(answer["recordMap"])
		})
	}
	requests.Wait()
	return answers, firstErr
}

// GetSignedFileURLs resolves signed download URLs for the given file requests
// through the getSignedFileUrls endpoint. The returned SignedURLResponse lists
// the signed URLs in the same order as urls. It returns an error if the upstream
// call fails.
func (c *Client) GetSignedFileURLs(ctx context.Context, urls []SignedURLRequest) (*SignedURLResponse, error) {
	c = c.normalized()
	requests := make([]any, 0, len(urls))
	for _, item := range urls {
		requests = append(requests, item)
	}
	out, err := c.fetchRead(ctx, "getSignedFileUrls", map[string]any{"urls": requests}, nil, nil)
	if err != nil {
		return nil, err
	}
	response := &SignedURLResponse{}
	for _, value := range notionrecordmap.AsSlice(out["signedUrls"]) {
		response.SignedURLs = append(response.SignedURLs, notionrecordmap.StringValue(value))
	}
	return response, nil
}

// AddSignedURLs resolves signed download URLs for any file-bearing blocks in
// recordMap and stores them under recordMap["signed_urls"]. Primary media are
// keyed by block ID, role assets by block ID plus a role suffix, and rich-text
// file assets by their source URL.
//
// The method resets recordMap["signed_urls"] first, and leaves it empty when no
// block refers to a signable file. Files are signed in batches. When a batch
// fails, or its answer does not have one URL for every file, the URLs of the
// other batches are stored and the error is returned; a rate limit or a
// cancelled context ends the remaining batches. Callers that can do with some
// of the files should treat the error as a warning.
func (c *Client) AddSignedURLs(ctx context.Context, recordMap map[string]any, contentBlockIDs []string) error {
	c = c.normalized()
	recordMap["signed_urls"] = map[string]any{}
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if len(contentBlockIDs) == 0 {
		contentBlockIDs = notionrecordmap.MapKeys(blocks)
	}
	contentBlockIDs = append([]string(nil), contentBlockIDs...)
	sort.Strings(contentBlockIDs)
	type signTarget struct {
		Request SignedURLRequest
		Keys    *idSet
	}
	targets := []signTarget{}
	targetByRequest := map[string]int{}
	addTarget := func(table, blockID, source string, keys ...string) {
		originalSource := source
		source = notionasset.SigningSource(source)
		if blockID == "" || source == "" {
			return
		}
		requestKey := table + "\x00" + blockID + "\x00" + source
		index, exists := targetByRequest[requestKey]
		if !exists {
			index = len(targets)
			targetByRequest[requestKey] = index
			targets = append(targets, signTarget{Request: SignedURLRequest{
				PermissionRecord: PermissionRecord{Table: table, ID: blockID},
				URL:              source,
			}, Keys: newIDSet()})
		}
		for _, key := range append([]string{source, originalSource}, keys...) {
			targets[index].Keys.add(strings.TrimSpace(key))
		}
	}
	blockKeys := newRecordKeyIndex(blocks)
	for _, blockID := range contentBlockIDs {
		block := notionrecordmap.GetBlockValue(blocks[blockKeys.key(blockID)])
		if block == nil {
			continue
		}
		blockType := notionrecordmap.StringValue(block["type"])
		// The ID is sent with every file of the block and is the record whose
		// permission Notion checks, so it has to be the ID the block is stored
		// under and not any text in its place.
		recordID := notionrecordmap.IDValue(block["id"])
		if notionid.CompactID(recordID) != notionid.CompactID(blockID) {
			continue
		}
		if signedBlockType(blockType) {
			addTarget("block", recordID, notionrecordmap.FirstPropertyText(notionrecordmap.AsMap(block["properties"])["source"]), recordID)
		}
		for _, visual := range notionrecordmap.Visuals(recordMap, block) {
			table, permissionID := "block", recordID
			if visual.CollectionID != "" {
				table, permissionID = "collection", visual.CollectionID
			}
			keys := []string{recordID + ":" + visual.Role}
			if visual.Role == "cover" && (blockType == "page" || blockType == "collection_view_page" || blockType == "collection_view") {
				keys = append(keys, recordID)
			}
			addTarget(table, permissionID, visual.Source, keys...)
		}
		for _, source := range richTextFileSources(notionrecordmap.AsMap(block["properties"])) {
			addTarget("block", recordID, source)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	signed := notionrecordmap.AsMap(recordMap["signed_urls"])
	var firstErr error
	batches := slices.Collect(slices.Chunk(targets, signedURLBatchSize))
	for group := range slices.Chunk(batches, signedURLConcurrency) {
		answers := make([]*SignedURLResponse, len(group))
		failures := make([]error, len(group))
		var requests sync.WaitGroup
		for i, batch := range group {
			requests.Go(func() {
				files := make([]SignedURLRequest, len(batch))
				for j, target := range batch {
					files[j] = target.Request
				}
				answers[i], failures[i] = c.GetSignedFileURLs(ctx, files)
			})
		}
		requests.Wait()
		stop := ctx.Err() != nil
		for i, batch := range group {
			err := failures[i]
			if err == nil && len(answers[i].SignedURLs) != len(batch) {
				err = fmt.Errorf("notion signed url count mismatch: got %d, want %d", len(answers[i].SignedURLs), len(batch))
			}
			if err != nil {
				var upstream *HTTPError
				if errors.As(err, &upstream) && (upstream.StatusCode == http.StatusTooManyRequests || upstream.Code == ErrorCodeMaxResponseBytesExceeded) {
					stop = true
				}
				if firstErr == nil {
					firstErr = fmt.Errorf("get signed file urls: %w", err)
				}
				continue
			}
			for j, target := range batch {
				if answers[i].SignedURLs[j] == "" {
					continue
				}
				for _, key := range target.Keys.ids {
					if key != "" {
						signed[key] = answers[i].SignedURLs[j]
					}
				}
			}
		}
		if stop {
			break
		}
	}
	return firstErr
}

const (
	signedURLBatchSize   = 250
	signedURLConcurrency = 3
)

// defaultRetryDelay is the wait before a read request is sent a second time.
const defaultRetryDelay = 500 * time.Millisecond

// maxRetryDelay is the longest Retry-After that is worth waiting for within a
// page fetch.
const maxRetryDelay = 5 * time.Second

// fetchRead retries one transient read failure. A rate limit needs an
// explicit short delay that fits within the remaining page deadline.
func (c *Client) fetchRead(ctx context.Context, endpoint string, body map[string]any, extraHeaders map[string]string, query url.Values) (map[string]any, error) {
	out, err := c.Fetch(ctx, endpoint, body, extraHeaders, query)
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	delay := c.retryDelay
	var upstream *HTTPError
	if errors.As(err, &upstream) {
		status := upstream.StatusCode
		if upstream.Code != "" || !(status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests && upstream.RetryAfterMS > 0) {
			return nil, err
		}
		delay = max(delay, time.Duration(upstream.RetryAfterMS)*time.Millisecond)
	} else if !IsTransportError(err) {
		return nil, err
	}
	deadline, bounded := ctx.Deadline()
	if delay > maxRetryDelay || bounded && time.Until(deadline) <= delay {
		return nil, err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return c.Fetch(ctx, endpoint, body, extraHeaders, query)
	}
}

func pageBudgetError() *HTTPError {
	return &HTTPError{
		StatusCode: http.StatusRequestEntityTooLarge,
		Code:       ErrorCodeMaxResponseBytesExceeded,
		Message:    "notion page needs too many requests or too much data",
	}
}

// Fetch performs a POST to the named Notion API endpoint with the given JSON
// body and returns the decoded response. extraHeaders and query are optional.
// Fetch attaches the configured auth token and active-user headers, caps the
// response body at the client's maxResponseBytes, and decodes JSON numbers
// losslessly via json.Number. A non-2xx status, an oversized body, or a decode
// failure is returned as an error; non-2xx responses are wrapped in *HTTPError
// with any parsed upstream message and Retry-After delay. Successful responses
// must carry a JSON Content-Type and stay within structural limits
// (maxDecodedDepth nesting levels, maxDecodedArrayLen items per array);
// violations are returned as *HTTPError with a machine-readable Code.
func (c *Client) Fetch(ctx context.Context, endpoint string, body map[string]any, extraHeaders map[string]string, query url.Values) (map[string]any, error) {
	c = c.normalized()
	if err := validateAPIBaseURL(c.apiBaseURL); err != nil {
		return nil, err
	}
	endpointURL := c.apiBaseURL + "/" + strings.TrimLeft(endpoint, "/")
	if len(query) > 0 {
		endpointURL += "?" + query.Encode()
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// A call outside GetPage has a budget of its own, which bounds the memory
	// that its one response may take.
	budget := fetchbudget.From(fetchbudget.With(ctx, c.maxResponseBytes))
	if !budget.Request() {
		return nil, pageBudgetError()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "unofficial-notion-go (+https://github.com/hwasub/unofficial-notion-go)")
	for key, value := range extraHeaders {
		req.Header.Set(key, value)
	}
	if c.authToken != "" {
		req.Header.Set("Cookie", "token_v2="+c.authToken)
	}
	if c.activeUser != "" {
		req.Header.Set("x-notion-active-user-header", c.activeUser)
	}
	// Options may supply a custom client for transport or test control, but the
	// auth cookie must never be forwarded by following an upstream redirect.
	httpClient := *c.httpClient
	httpClient.CheckRedirect = rejectRedirects
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// normalized guarantees maxResponseBytes > 0. Read one extra byte so we can
	// distinguish "exactly at the limit" from "over the limit".
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if err != nil {
		// What arrived counts, or a server could send any amount in responses
		// that break off.
		budget.Response(int64(len(data)))
		return nil, fmt.Errorf("read notion response: %w", err)
	}
	if int64(len(data)) > c.maxResponseBytes {
		budget.Response(int64(len(data)))
		return nil, &HTTPError{
			StatusCode: http.StatusRequestEntityTooLarge,
			Code:       ErrorCodeMaxResponseBytesExceeded,
			Message:    "notion response exceeded max response bytes",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if !budget.Response(int64(len(data))) {
			return nil, pageBudgetError()
		}
		message := strings.TrimSpace(string(data[:min(len(data), 2*maxErrorMessageBytes)]))
		if message == "" || strings.HasPrefix(message, "<") {
			// An empty body or the HTML page of a proxy explains nothing.
			message = notionrecordmap.FirstNonEmpty(http.StatusText(resp.StatusCode), fmt.Sprintf("HTTP status %d", resp.StatusCode))
		}
		// An error of Notion is a small object. A large body is not decoded just
		// to look for a message in it.
		var parsed map[string]any
		if len(data) <= maxErrorBodyBytes && json.Unmarshal(data, &parsed) == nil {
			for _, key := range []string{"message", "error", "name"} {
				if value, ok := parsed[key].(string); ok && strings.TrimSpace(value) != "" {
					message = strings.TrimSpace(value)
					break
				}
			}
		}
		hint := resp.Header.Get("Retry-After")
		if hint == "" && resp.StatusCode == http.StatusTooManyRequests {
			hint = notionrecordmap.StringValue(notionrecordmap.AsMap(parsed["clientData"])["retryAfter"])
		}
		return nil, &HTTPError{
			StatusCode:   resp.StatusCode,
			Message:      truncateErrorMessage(notionasset.StripURLQueries(message)),
			RetryAfterMS: RetryAfterToMS(hint, time.Now()),
		}
	}
	// Checked after the non-2xx branch on purpose: upstream error bodies are
	// parsed for messages regardless of their declared type. A missing header
	// is tolerated (some proxies strip it); only an explicit non-JSON type is
	// rejected — the JSON decode below still guards the headerless case.
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		mediaType, _, _ := mime.ParseMediaType(contentType)
		if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
			return nil, &HTTPError{
				StatusCode: http.StatusBadGateway,
				Code:       ErrorCodeUnexpectedContentType,
				Message:    truncateErrorMessage(fmt.Sprintf("notion response content-type %q is not JSON", mediaType)),
			}
		}
	}
	// The decoded response takes several times the memory of its text, and far
	// more when it is made of many small values. The page budget counts that
	// memory, and counts it before the response is decoded.
	decodedSize, ok := jsonsize.Estimate(data)
	if !ok {
		return nil, tooDeepError()
	}
	if !budget.Response(decodedSize) {
		return nil, pageBudgetError()
	}
	var out map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		return nil, &HTTPError{
			StatusCode: http.StatusBadGateway,
			Code:       ErrorCodeMalformedResponse,
			Message:    "notion response is not valid JSON: " + err.Error(),
		}
	}
	// Reject responses with extra data after the first JSON value (e.g.
	// `{"ok":true} trailing`). A well-formed body decodes exactly one value, so
	// the next Decode must report EOF; anything else is a malformed response.
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, &HTTPError{
			StatusCode: http.StatusBadGateway,
			Code:       ErrorCodeMalformedResponse,
			Message:    "notion response contains trailing data after the JSON body",
		}
	}
	if err := validateDecodedStructure(out); err != nil {
		return nil, err
	}
	return out, nil
}

// validateDecodedStructure rejects decoded responses that nest deeper than
// maxDecodedDepth or carry arrays longer than maxDecodedArrayLen. Downstream
// consumers such as Scrub recurse through nested JSON values, so a hostile
// payload could otherwise overflow their stacks; the walk itself is iterative
// for the same reason. Chains of blocks linked by ID are a separate concern,
// bounded by notionrecordmap.MaxContentDepth in the content traversals.
func validateDecodedStructure(value any) error {
	type frame struct {
		value any
		depth int
	}
	stack := []frame{{value: value, depth: 1}}
	for len(stack) > 0 {
		next := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		var children []any
		switch typed := next.value.(type) {
		case map[string]any:
			children = make([]any, 0, len(typed))
			for _, child := range typed {
				children = append(children, child)
			}
		case []any:
			if len(typed) > maxDecodedArrayLen {
				return &HTTPError{
					StatusCode: http.StatusBadGateway,
					Code:       ErrorCodeMalformedResponse,
					Message:    fmt.Sprintf("notion response array exceeds %d items", maxDecodedArrayLen),
				}
			}
			children = typed
		default:
			continue
		}
		if len(children) > 0 && next.depth >= maxDecodedDepth {
			return tooDeepError()
		}
		for _, child := range children {
			stack = append(stack, frame{value: child, depth: next.depth + 1})
		}
	}
	return nil
}

func tooDeepError() *HTTPError {
	return &HTTPError{
		StatusCode: http.StatusBadGateway,
		Code:       ErrorCodeMalformedResponse,
		Message:    fmt.Sprintf("notion response nests deeper than %d levels", maxDecodedDepth),
	}
}

type collectionInstance struct {
	CollectionID string
	ViewID       string
	SpaceID      string
	View         map[string]any
	QueryView    map[string]any
}

type collectionFetchResult struct {
	Instance collectionInstance
	Data     map[string]any
	Err      error
}

func (c *Client) fetchCollections(ctx context.Context, instances []collectionInstance, opts PageOptions) []collectionFetchResult {
	results := make([]collectionFetchResult, len(instances))
	if len(instances) == 0 {
		return results
	}
	workerCount := opts.Concurrency
	if workerCount <= 0 {
		workerCount = 1
	}
	if workerCount > len(instances) {
		workerCount = len(instances)
	}

	jobs := make(chan int)
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				instance := instances[index]
				// Keep draining the channel (an early return would deadlock the
				// unbuffered producer below) but stop issuing upstream calls once
				// the caller's context is done.
				if err := ctx.Err(); err != nil {
					results[index] = collectionFetchResult{Instance: instance, Err: err}
					continue
				}
				data, err := c.getCollectionData(ctx, instance, CollectionOptions{
					Limit:        opts.CollectionReducerLimit,
					UserTimeZone: opts.UserTimeZone,
					SpaceID:      instance.SpaceID,
				})
				results[index] = collectionFetchResult{
					Instance: instance,
					Data:     data,
					Err:      err,
				}
			}
		}()
	}
	for index := range instances {
		jobs <- index
	}
	close(jobs)
	wg.Wait()
	return results
}

// collectionViewFilter returns the filter of a view. Notion applies the quick
// filters above a view (format.property_filters) and its advanced filter
// (query2.filter) together, so rows have to match both. The advanced filter
// stays nested, because its own conditions may be joined by "or".
func collectionViewFilter(view map[string]any, query2 map[string]any) map[string]any {
	filters := []any{}
	for _, entry := range notionrecordmap.AsSlice(notionrecordmap.AsMap(view["format"])["property_filters"]) {
		quick := notionrecordmap.AsMap(notionrecordmap.AsMap(entry)["filter"])
		filters = append(filters, map[string]any{"filter": quick["filter"], "property": quick["property"]})
	}
	if advanced := notionrecordmap.AsMap(query2["filter"]); advanced != nil {
		if len(filters) == 0 {
			return advanced
		}
		filters = append(filters, advanced)
	}
	return map[string]any{"filters": filters, "operator": "and"}
}

// collectionViewSorts extracts the view's sort specs in the shape the
// queryCollection loader expects ([{property, direction}], passed through
// verbatim). Modern views store them in query2.sort; legacy views in
// query.sort. Setting them explicitly after the query2 merge covers both
// shapes and the grouped branch, whose loader otherwise carries no sort.
func collectionViewSorts(view map[string]any, query2 map[string]any) []any {
	sorts := notionrecordmap.AsSlice(query2["sort"])
	if len(sorts) == 0 {
		sorts = notionrecordmap.AsSlice(notionrecordmap.AsMap(view["query"])["sort"])
	}
	if sorts == nil {
		sorts = []any{}
	}
	return sorts
}

func collectionInstances(recordMap map[string]any, contentBlockIDs []string, warnings *PageWarnings) []collectionInstance {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	views := notionrecordmap.AsMap(recordMap["collection_view"])
	out := []collectionInstance{}
	denied := func() {
		if warnings != nil && !slices.Contains(warnings.Collections, notionrecordmap.ErrDatabasePrivate) {
			warnings.Collections = append(warnings.Collections, notionrecordmap.ErrDatabasePrivate)
		}
	}
	seen := map[[3]string]bool{}
	for _, id := range contentBlockIDs {
		block := notionrecordmap.GetBlockValue(blocks[id])
		if block == nil {
			continue
		}
		blockType := notionrecordmap.StringValue(block["type"])
		if blockType != "collection_view" && blockType != "collection_view_page" {
			continue
		}
		fallback := notionrecordmap.GetBlockCollectionID(block, recordMap)
		viewIDs := notionrecordmap.AsSlice(block["view_ids"])
		if len(viewIDs) == 0 && notionrecordmap.DatabaseDenied(recordMap, fallback, "") {
			denied()
		}
		for _, viewID := range viewIDs {
			if viewID := notionrecordmap.IDValue(viewID); viewID != "" {
				raw := views[notionrecordmap.RecordKey(views, viewID)]
				view := notionrecordmap.GetBlockValue(raw)
				collectionID := notionrecordmap.ViewCollectionID(view, fallback)
				if notionrecordmap.DatabaseDenied(recordMap, collectionID, viewID) {
					denied()
					continue
				}
				if collectionID == "" || notionrecordmap.StringValue(view["type"]) == "" {
					continue
				}
				queryView, spaceID := notionrecordmap.QueryView(recordMap, collectionID, view, block)
				if key := [3]string{collectionID, viewID, spaceID}; !seen[key] {
					seen[key] = true
					out = append(out, collectionInstance{
						CollectionID: collectionID,
						ViewID:       viewID,
						SpaceID:      spaceID,
						View:         view,
						QueryView:    queryView,
					})
				}
			}
		}
	}
	return out
}

func mergeMap(target map[string]any, source map[string]any) {
	for key, value := range source {
		if !notionrecordmap.AccessDenied(target[key]) {
			target[key] = value
		}
	}
}

// recordKeyIndex resolves record IDs to their keys in one record map table,
// whose keys may use the compact or hyphenated ID form. A direct key hit costs
// one map lookup; the index of record IDs, needed only for keys stored in
// another form, is built once on the first miss. Build a new index after the
// table changes.
type recordKeyIndex struct {
	records map[string]any
	byID    map[string]string
}

func newRecordKeyIndex(records map[string]any) *recordKeyIndex {
	return &recordKeyIndex{records: records}
}

func (x *recordKeyIndex) key(id string) string {
	if len(x.records) == 0 || id == "" {
		return ""
	}
	if notionrecordmap.GetBlockValue(x.records[id]) != nil {
		return id
	}
	normalized := notionid.ParsePageIDForAPI(id, true)
	if normalized == "" {
		normalized = id
	}
	for _, candidate := range []string{normalized, notionid.UUIDToID(normalized)} {
		if notionrecordmap.GetBlockValue(x.records[candidate]) != nil {
			return candidate
		}
	}
	if x.byID == nil {
		x.byID = make(map[string]string, len(x.records))
		for key, value := range x.records {
			record := notionrecordmap.GetBlockValue(value)
			if record == nil {
				continue
			}
			parsed := notionid.ParsePageIDForAPI(notionrecordmap.StringValue(record["id"]), true)
			if existing, ok := x.byID[parsed]; parsed == "" || (ok && existing <= key) {
				continue
			}
			x.byID[parsed] = key
		}
	}
	return x.byID[normalized]
}

func (x *recordKeyIndex) has(id string) bool {
	return notionrecordmap.Known(x.records[notionrecordmap.RecordKey(x.records, id)]) || x.key(id) != ""
}

func recordMapBlockKey(blocks map[string]any, id string) string {
	return newRecordKeyIndex(blocks).key(id)
}

func recordMapHasBlockID(blocks map[string]any, id string) bool {
	return recordMapBlockKey(blocks, id) != ""
}

func pageNotFoundError(pageID string) *HTTPError {
	return &HTTPError{
		StatusCode: http.StatusNotFound,
		Code:       ErrorCodePageNotFound,
		Message:    fmt.Sprintf("notion page not found: %q; check the link and that the page is shared to the web", notionid.UUIDToID(pageID)),
	}
}

func missingBlocksError(count int) *HTTPError {
	return &HTTPError{
		StatusCode: http.StatusBadGateway,
		Code:       ErrorCodeMissingBlocks,
		Message:    fmt.Sprintf("notion response omitted %d referenced block(s). Set AllowMissingMentions for unavailable mentions or MaxMissingBlocks to accept a partial page", count),
	}
}

func enforceMaxBlocks(recordMap map[string]any, maxBlocks int) error {
	if maxBlocks <= 0 {
		return nil
	}
	if len(notionrecordmap.AsMap(recordMap["block"])) > maxBlocks {
		return maxBlocksExceededError(maxBlocks)
	}
	return nil
}

func enforceRecordMapMergeMaxBlocks(target map[string]any, source map[string]any, maxBlocks int) error {
	if maxBlocks <= 0 || source == nil {
		return nil
	}
	return enforceMapMergeMaxBlocks(notionrecordmap.AsMap(target["block"]), notionrecordmap.AsMap(source["block"]), maxBlocks)
}

func enforceMapMergeMaxBlocks(target map[string]any, source map[string]any, maxBlocks int) error {
	if maxBlocks <= 0 || source == nil {
		return nil
	}
	if notionrecordmap.MergedCountExceeds(target, source, maxBlocks) {
		return maxBlocksExceededError(maxBlocks)
	}
	return nil
}

func maxBlocksExceededError(maxBlocks int) *HTTPError {
	return &HTTPError{
		StatusCode: http.StatusRequestEntityTooLarge,
		Code:       ErrorCodeMaxBlocksExceeded,
		Message:    fmt.Sprintf("max block limit exceeded (%d)", maxBlocks),
	}
}

func signedBlockType(blockType string) bool {
	switch blockType {
	case "pdf", "audio", "video", "file", "image":
		return true
	default:
		return false
	}
}

func signableFileSource(source string) bool { return notionasset.SigningSource(source) != "" }

func richTextFileSources(properties map[string]any) []string {
	keys := make([]string, 0, len(properties))
	for key := range properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	sources := newIDSet()
	for _, key := range keys {
		for _, rawPart := range notionrecordmap.AsSlice(properties[key]) {
			part := notionrecordmap.AsSlice(rawPart)
			if len(part) == 0 || notionrecordmap.Suggested(part) {
				continue
			}
			if source := notionrecordmap.StringValue(part[0]); signableFileSource(source) {
				sources.add(strings.TrimSpace(source))
			}
			if len(part) < 2 {
				continue
			}
			for _, rawDecoration := range notionrecordmap.AsSlice(part[1]) {
				decoration := notionrecordmap.AsSlice(rawDecoration)
				if len(decoration) < 2 {
					continue
				}
				switch notionrecordmap.StringValue(decoration[0]) {
				case "a":
					if source := notionrecordmap.StringValue(decoration[1]); signableFileSource(source) {
						sources.add(strings.TrimSpace(source))
					}
				case "lm":
					metadata := notionrecordmap.AsMap(decoration[1])
					for _, field := range []string{"icon_url", "thumbnail_url"} {
						if source := notionrecordmap.StringValue(metadata[field]); signableFileSource(source) {
							sources.add(strings.TrimSpace(source))
						}
					}
				}
			}
		}
	}
	return sources.ids
}
