package notionapi

import (
	"context"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// pageContentCoverBlocksPerRow bounds how far into a gallery or board row's
// page content the cover search reaches: only the first 32 content blocks are
// loaded, so a row whose first image sits deeper keeps an empty cover instead
// of pulling its whole page, and a repeated call finds nothing left to load.
const pageContentCoverBlocksPerRow = 32

// pageContentCoverMaxBlocks bounds the cover blocks loaded by one call. Covers
// are cosmetic, so they may also use only a quarter of the room MaxBlocks
// leaves, keeping the rest for content such as rows added by collection
// repair.
const pageContentCoverMaxBlocks = 256

// maxUserReferenceDepth bounds the recursion through rich-text values while
// collecting user references.
const maxUserReferenceDepth = 32

// LoadReferencedRecords loads the records a record map refers to but lacks:
// the collection and view records of its collection blocks, the page-content
// cover blocks of gallery and board cards, and the users named by mentions and
// person properties. GetPage does this itself when FetchMissingBlocks or
// FetchCollections is set; call it again after adding rows to a record map,
// for example by querying more collection results. It considers every block
// in the record map and sends no request when nothing is missing. A failure to
// load collection or view records is returned for a cancelled context or under
// opts.ThrowOnCollectionErrors; cover and user records are cosmetic, so their
// failures are returned only under opts.ThrowOnCollectionErrors.
func (c *Client) LoadReferencedRecords(ctx context.Context, recordMap map[string]any, opts PageOptions) error {
	c = c.normalized()
	blockIDs := notionrecordmap.MapKeys(notionrecordmap.AsMap(recordMap["block"]))
	sort.Strings(blockIDs)
	if err := supplementalError(ctx, c.syncCollectionRecords(ctx, recordMap, blockIDs, opts.ChunkLimit), opts); err != nil {
		return err
	}
	if err := optionalError(c.syncPageContentCovers(ctx, recordMap, opts.ChunkLimit, opts.MaxBlocks), opts); err != nil {
		return err
	}
	return optionalError(c.syncReferencedUsers(ctx, recordMap, opts.ChunkLimit), opts)
}

// syncRecords fetches records of one table through syncRecordValuesMain in
// batches of batchSize and returns them keyed by ID, in the same boxed shape
// the upstream uses for every record map table. Requests use the pointer form
// because the upstream ignores the flat form for some tables (notion_user).
func (c *Client) syncRecords(ctx context.Context, table string, ids []string, batchSize int) (map[string]any, error) {
	if batchSize <= 0 {
		batchSize = 100
	}
	records := map[string]any{}
	for start := 0; start < len(ids); start += batchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+batchSize, len(ids))
		requests := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			requests = append(requests, map[string]any{
				"pointer": map[string]any{"table": table, "id": id},
				"version": -1,
			})
		}
		response, err := c.Fetch(ctx, "syncRecordValuesMain", map[string]any{"requests": requests}, nil, nil)
		if err != nil {
			return nil, err
		}
		mergeMap(records, notionrecordmap.AsMap(notionrecordmap.AsMap(response["recordMap"])[table]))
	}
	return records, nil
}

// syncCollectionRecords loads the collection_view and collection records that
// collection blocks on the page refer to but the record map lacks. Those
// records only arrive with the first loadPageChunk response, so a database
// block that was loaded later (a long page, or a block nested in a toggle or
// column) would otherwise be queried without its view and rendered without
// one. Views are loaded first because a linked database names its collection
// only through its view's collection_pointer.
func (c *Client) syncCollectionRecords(ctx context.Context, recordMap map[string]any, contentBlockIDs []string, batchSize int) error {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	collectionBlocks := []map[string]any{}
	for _, id := range contentBlockIDs {
		block := notionrecordmap.GetBlockValue(blocks[id])
		if block == nil {
			continue
		}
		switch notionrecordmap.StringValue(block["type"]) {
		case "collection_view", "collection_view_page":
			collectionBlocks = append(collectionBlocks, block)
		}
	}
	if len(collectionBlocks) == 0 {
		return nil
	}

	views := ensureMap(recordMap, "collection_view")
	knownViews := newRecordKeyIndex(views)
	missingViews := newIDSet()
	for _, block := range collectionBlocks {
		for _, rawID := range notionrecordmap.AsSlice(block["view_ids"]) {
			if viewID := notionrecordmap.StringValue(rawID); viewID != "" && !knownViews.has(viewID) {
				missingViews.add(viewID)
			}
		}
	}
	if len(missingViews.ids) > 0 {
		records, err := c.syncRecords(ctx, "collection_view", missingViews.ids, batchSize)
		if err != nil {
			return err
		}
		mergeMap(views, records)
	}

	collections := ensureMap(recordMap, "collection")
	knownCollections := newRecordKeyIndex(collections)
	missingCollections := newIDSet()
	for _, block := range collectionBlocks {
		if collectionID := notionrecordmap.GetBlockCollectionID(block, recordMap); collectionID != "" && !knownCollections.has(collectionID) {
			missingCollections.add(collectionID)
		}
	}
	if len(missingCollections.ids) > 0 {
		records, err := c.syncRecords(ctx, "collection", missingCollections.ids, batchSize)
		if err != nil {
			return err
		}
		mergeMap(collections, records)
	}
	return nil
}

// syncPageContentCovers loads the content blocks that gallery and board cards
// need when their cover is taken from the row's page content. queryCollection
// returns only a short prefix of each row page's content, so a row whose first
// image sits past that prefix would show an empty cover. Rows that already have
// a loaded image, or no unloaded content, cost nothing; otherwise the missing
// blocks of every such row are fetched together, capped per row and by
// maxBlocks.
func (c *Client) syncPageContentCovers(ctx context.Context, recordMap map[string]any, batchSize int, maxBlocks int) error {
	blocks := ensureMap(recordMap, "block")
	views := newRecordKeyIndex(notionrecordmap.AsMap(recordMap["collection_view"]))
	queries := notionrecordmap.AsMap(recordMap["collection_query"])
	pending := newIDSet()
	for _, collectionID := range sortedKeys(queries) {
		byView := notionrecordmap.AsMap(queries[collectionID])
		for _, viewID := range sortedKeys(byView) {
			if !pageContentCoverView(notionrecordmap.GetBlockValue(views.records[views.key(viewID)])) {
				continue
			}
			for _, rowID := range reducerRowIDs(notionrecordmap.AsMap(byView[viewID])) {
				row := notionrecordmap.GetBlockValue(blocks[rowID])
				if row == nil {
					continue
				}
				missing := []string{}
				hasImage := false
				content := notionrecordmap.AsSlice(row["content"])
				for _, rawID := range content[:min(len(content), pageContentCoverBlocksPerRow)] {
					id := notionrecordmap.StringValue(rawID)
					if id == "" {
						continue
					}
					if child := notionrecordmap.GetBlockValue(blocks[id]); child != nil {
						if notionrecordmap.StringValue(child["type"]) == "image" {
							hasImage = true
							break
						}
						continue
					}
					missing = append(missing, id)
				}
				if !hasImage {
					for _, id := range missing {
						pending.add(id)
					}
				}
			}
		}
	}
	limit := pageContentCoverMaxBlocks
	if maxBlocks > 0 {
		limit = min(limit, max(maxBlocks-len(blocks), 0)/4)
	}
	ids := pending.ids[:min(len(pending.ids), limit)]
	if len(ids) == 0 {
		return nil
	}
	records, err := c.syncRecords(ctx, "block", ids, batchSize)
	if err != nil {
		return err
	}
	if err := enforceMapMergeMaxBlocks(blocks, records, maxBlocks); err != nil {
		return err
	}
	mergeMap(blocks, records)
	return nil
}

// syncReferencedUsers loads the notion_user records that block properties refer
// to through the ["u", userId] rich-text decoration (user mentions and person
// properties). loadPageChunk and queryCollection never return them.
func (c *Client) syncReferencedUsers(ctx context.Context, recordMap map[string]any, batchSize int) error {
	users := ensureMap(recordMap, "notion_user")
	referenced := newIDSet()
	for _, value := range notionrecordmap.AsMap(recordMap["block"]) {
		if block := notionrecordmap.GetBlockValue(value); block != nil {
			collectUserReferences(block["properties"], referenced, 0)
		}
	}
	known := newRecordKeyIndex(users)
	missing := []string{}
	for _, id := range referenced.ids {
		if !known.has(id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	records, err := c.syncRecords(ctx, "notion_user", missing, batchSize)
	if err != nil {
		return err
	}
	mergeMap(users, records)
	return nil
}

func collectUserReferences(value any, ids *idSet, depth int) {
	if depth > maxUserReferenceDepth {
		return
	}
	switch typed := value.(type) {
	case []any:
		if len(typed) >= 2 && notionrecordmap.StringValue(typed[0]) == "u" {
			if id := notionrecordmap.StringValue(typed[1]); id != "" {
				ids.add(id)
				return
			}
		}
		for _, child := range typed {
			collectUserReferences(child, ids, depth+1)
		}
	case map[string]any:
		for _, child := range typed {
			collectUserReferences(child, ids, depth+1)
		}
	}
}

func pageContentCoverView(view map[string]any) bool {
	format := notionrecordmap.AsMap(view["format"])
	var cover map[string]any
	switch notionrecordmap.StringValue(view["type"]) {
	case "gallery":
		cover = notionrecordmap.AsMap(format["gallery_cover"])
	case "board":
		cover = notionrecordmap.AsMap(format["board_cover"])
	default:
		return false
	}
	switch notionrecordmap.StringValue(cover["type"]) {
	case "page_content", "page_content_first":
		return true
	default:
		return false
	}
}

// reducerRowIDs returns the row IDs of a view's reducer results: the ungrouped
// collection_group_results and every grouped "results:*" reducer.
func reducerRowIDs(results map[string]any) []string {
	ids := newIDSet()
	add := func(value any) {
		for _, rawID := range notionrecordmap.AsSlice(notionrecordmap.AsMap(value)["blockIds"]) {
			if id := notionrecordmap.StringValue(rawID); id != "" {
				ids.add(id)
			}
		}
	}
	add(results["collection_group_results"])
	for _, key := range sortedKeys(results) {
		if strings.HasPrefix(key, "results:") {
			add(results[key])
		}
	}
	return ids.ids
}

type idSet struct {
	ids  []string
	seen map[string]struct{}
}

func newIDSet() *idSet {
	return &idSet{seen: map[string]struct{}{}}
}

func (s *idSet) add(id string) {
	if _, ok := s.seen[id]; ok {
		return
	}
	s.seen[id] = struct{}{}
	s.ids = append(s.ids, id)
}

func sortedKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
