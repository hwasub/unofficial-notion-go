package notionapi

import (
	"context"
	"maps"
	"sort"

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
// for example by querying more collection results. It considers every block unless
// ReferenceRootID is set and sends no request when nothing is missing. A failure to
// load collection or view records is returned for a cancelled context or under
// opts.ThrowOnCollectionErrors, upon rate limiting or budget exhaustion.
// Missing query rows are loaded before covers. Cover and user records are cosmetic, so their
// failures are returned only under opts.ThrowOnCollectionErrors.
func (c *Client) LoadReferencedRecords(ctx context.Context, recordMap map[string]any, opts PageOptions) error {
	c = c.normalized()
	defer notionrecordmap.RedactDenied(recordMap)
	if opts.LinkChildDatabases && opts.ReferenceRootID != "" {
		notionrecordmap.LinkChildDatabases(recordMap, opts.ReferenceRootID, true)
	}
	var blockIDs []string
	if opts.ReferenceRootID != "" {
		blockIDs = notionrecordmap.WalkPage(recordMap, opts.ReferenceRootID).Content
	} else {
		blockIDs = sortedKeys(notionrecordmap.AsMap(recordMap["block"]))
	}
	if err := supplementalError(ctx, c.syncCollectionRecords(ctx, recordMap, blockIDs, opts.ChunkLimit, opts.ReferenceRootID), opts); err != nil {
		return err
	}
	if opts.LinkChildDatabases && opts.ReferenceRootID != "" {
		notionrecordmap.LinkChildDatabases(recordMap, opts.ReferenceRootID, true)
	}
	notionrecordmap.DropDeniedQueries(recordMap)
	source := recordMap
	notionrecordmap.EnsureMap(source, "block")
	notionrecordmap.EnsureMap(source, "notion_user")
	if opts.ReferenceRootID != "" {
		recordMap = maps.Clone(source)
		recordMap["collection_query"] = visibleQueries(source, blockIDs)
	}
	if err := supplementalError(ctx, c.syncCollectionRows(ctx, recordMap, opts), opts); err != nil {
		return err
	}
	if err := optionalError(c.syncPageContentCovers(ctx, recordMap, opts.ChunkLimit, opts.MaxBlocks), opts); err != nil {
		return err
	}
	if opts.ReferenceRootID != "" {
		recordMap, _ = notionrecordmap.PageAssets(recordMap, opts.ReferenceRootID)
	}
	if err := optionalError(c.syncEmojis(ctx, source, recordMap, opts.ChunkLimit), opts); err != nil {
		return err
	}
	return optionalError(c.syncReferencedUsers(ctx, recordMap, opts.ChunkLimit), opts)
}

// syncRecords fetches records of one table through syncRecordValuesMain in
// batches of batchSize and returns them keyed by ID, in the same boxed shape
// the upstream uses for every record map table. Requests use the pointer form
// because the upstream ignores the flat form for some tables (notion_user).
func (c *Client) syncRecords(ctx context.Context, table string, ids []string, batchSize int) (map[string]any, error) {
	return c.syncPointers(ctx, table, ids, batchSize, nil)
}

func (c *Client) syncPointers(ctx context.Context, table string, ids []string, batchSize int, spaces map[string]string) (map[string]any, error) {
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
			pointer := map[string]any{"table": table, "id": id}
			if space := spaces[id]; space != "" {
				pointer["spaceId"] = space
			}
			requests = append(requests, map[string]any{
				"pointer": pointer,
				"version": -1,
			})
		}
		response, err := c.fetchRead(ctx, "syncRecordValuesMain", map[string]any{"requests": requests}, nil, nil)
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
func (c *Client) syncCollectionRecords(ctx context.Context, recordMap map[string]any, contentBlockIDs []string, batchSize int, root string) error {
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
	row := notionrecordmap.GetBlockValue(blocks[notionrecordmap.RecordKey(blocks, root)])
	parent := ""
	if row["parent_table"] == "collection" {
		parent = notionrecordmap.IDValue(row["parent_id"])
	}
	if len(collectionBlocks) == 0 && parent == "" {
		return nil
	}

	views := notionrecordmap.EnsureMap(recordMap, "collection_view")
	knownViews := newRecordKeyIndex(views)
	missingViews := newIDSet()
	for _, block := range collectionBlocks {
		for _, rawID := range notionrecordmap.AsSlice(block["view_ids"]) {
			if viewID := notionrecordmap.IDValue(rawID); viewID != "" && !knownViews.has(viewID) {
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

	collections := notionrecordmap.EnsureMap(recordMap, "collection")
	knownCollections := newRecordKeyIndex(collections)
	missingCollections := newIDSet()
	if parent != "" && !knownCollections.has(parent) {
		missingCollections.add(parent)
	}
	for _, block := range collectionBlocks {
		fallback := notionrecordmap.GetBlockCollectionID(block, recordMap)
		if fallback != "" && !knownCollections.has(fallback) {
			missingCollections.add(fallback)
		}
		for _, rawID := range notionrecordmap.AsSlice(block["view_ids"]) {
			view := notionrecordmap.GetBlockValue(views[notionrecordmap.RecordKey(views, notionrecordmap.IDValue(rawID))])
			if cid := notionrecordmap.ViewCollectionID(view, ""); cid != "" && !knownCollections.has(cid) {
				missingCollections.add(cid)
			}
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
	blocks := notionrecordmap.EnsureMap(recordMap, "block")
	limit := pageContentCoverMaxBlocks
	if maxBlocks > 0 {
		limit = min(limit, max(maxBlocks-len(blocks), 0)/4)
	}
	if limit == 0 {
		return nil
	}
	views := newRecordKeyIndex(notionrecordmap.AsMap(recordMap["collection_view"]))
	queries := notionrecordmap.AsMap(recordMap["collection_query"])
	pending := newIDSet()
collect:
	for _, collectionID := range sortedKeys(queries) {
		byView := notionrecordmap.AsMap(queries[collectionID])
		for _, viewID := range sortedKeys(byView) {
			if !notionrecordmap.PageContentCoverView(notionrecordmap.GetBlockValue(views.records[views.key(viewID)])) {
				continue
			}
			for _, rowID := range notionrecordmap.QueryRows(recordMap, collectionID, viewID, notionrecordmap.AsMap(byView[viewID])) {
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
					raw := blocks[notionrecordmap.RecordKey(blocks, id)]
					if notionrecordmap.Known(raw) {
						child := notionrecordmap.GetBlockValue(raw)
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
						if len(pending.ids) == limit {
							break collect
						}
					}
				}
			}
		}
	}
	ids := pending.ids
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
	users := notionrecordmap.EnsureMap(recordMap, "notion_user")
	referenced := newIDSet()
	people, _ := recordMap["group_people"].([]string)
	for _, id := range people {
		referenced.add(id)
	}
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

// Notion can list every matching row ID but include only the first thousand
// records. Load the rest once across views, within the same page budget.
func (c *Client) syncCollectionRows(ctx context.Context, rm map[string]any, opts PageOptions) error {
	blocks := notionrecordmap.EnsureMap(rm, "block")
	known := newRecordKeyIndex(blocks)
	missing := newIDSet()
	queries := notionrecordmap.AsMap(rm["collection_query"])
	for _, cid := range sortedKeys(queries) {
		byView := notionrecordmap.AsMap(queries[cid])
		for _, vid := range sortedKeys(byView) {
			for _, id := range notionrecordmap.QueryRows(rm, cid, vid, notionrecordmap.AsMap(byView[vid])) {
				if !known.has(id) {
					missing.add(id)
					if opts.MaxBlocks > 0 && len(blocks)+len(missing.ids) > opts.MaxBlocks {
						return maxBlocksExceededError(opts.MaxBlocks)
					}
				}
			}
		}
	}
	if len(missing.ids) == 0 {
		return nil
	}
	records, err := c.syncRecords(ctx, "block", missing.ids, opts.ChunkLimit)
	if err != nil {
		return err
	}
	if err := enforceMapMergeMaxBlocks(blocks, records, opts.MaxBlocks); err != nil {
		return err
	}
	mergeMap(blocks, records)
	return nil
}

func (c *Client) syncEmojis(ctx context.Context, rm, visible map[string]any, batchSize int) error {
	refs := notionrecordmap.EmojiReferences(visible)
	known := newRecordKeyIndex(notionrecordmap.AsMap(rm["custom_emoji"]))
	var missing []string
	for id, space := range refs {
		if space != "" && !known.has(id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	records, err := c.syncPointers(ctx, "custom_emoji", missing, batchSize, refs)
	if err != nil {
		return err
	}
	mergeMap(notionrecordmap.EnsureMap(rm, "custom_emoji"), records)
	return nil
}

func visibleQueries(rm map[string]any, ids []string) map[string]any {
	queries := notionrecordmap.AsMap(rm["collection_query"])
	scoped := map[string]any{}
	for _, instance := range collectionInstances(rm, ids, nil) {
		cid := notionrecordmap.RecordKey(queries, instance.CollectionID)
		byView := notionrecordmap.AsMap(queries[cid])
		vid := notionrecordmap.RecordKey(byView, instance.ViewID)
		if result := byView[vid]; result != nil {
			notionrecordmap.EnsureMap(scoped, cid)[vid] = result
		}
	}
	return scoped
}
