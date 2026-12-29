package ingest

import (
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/notionasset"
	"github.com/hwasub/unofficial-notion-go/internal/notionid"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

type blockAsset struct {
	CollectionID string
	BlockID      string
	Source       string
	SignedURL    string
}

// Bounds on what a page may name as assets. A page reaches neither unless it
// was written to: text such as "/icons/1,/icons/2,…" names an asset every few
// bytes, and each asset takes some hundred bytes more than its name.
const (
	maxCollectedAssets      = 10000
	maxAssetSourcesPerValue = 1000
)

// CollectAssets discovers the Notion-hosted assets referenced by a page,
// returning one AssetSnapshot per asset in a stable order: page content first
// (following collection-query result order for collection views), then icons
// of linked pages and custom emojis. Only Notion-hosted sources are
// included; assets without a usable source or signed URL are skipped. It
// returns the first 10,000 assets of a page that names more.
func CollectAssets(recordMap NormalizedRecordMap, pageID string) []AssetSnapshot {
	assets, _ := collectAssets(recordMap, pageID)
	return assets
}

// collectAssets is CollectAssets with the number of assets the page names,
// which is larger than len(assets) when the page names more than are returned.
func collectAssets(recordMap NormalizedRecordMap, pageID string) (assets []AssetSnapshot, total int) {
	blocks := recordMap.Block
	raw := map[string]any{"block": asTable(blocks), "collection_view": asTable(recordMap.CollectionView), "collection_query": recordMap.CollectionQuery, "collection": asTable(recordMap.Collection)}
	scoped, ids := notionrecordmap.PageAssets(raw, pageID)
	visible := notionrecordmap.AsMap(scoped["block"])
	assets = []AssetSnapshot{}
	now := time.Now()
	for _, id := range ids {
		block := notionrecordmap.GetBlockValue(visible[id])
		found, more := blockAssets(recordMap, scoped, block, maxCollectedAssets-len(assets))
		total += more
		for _, asset := range found {
			if asset.Source == "" && asset.SignedURL == "" {
				continue
			}
			total++
			if len(assets) >= maxCollectedAssets {
				continue
			}
			download := notionrecordmap.FirstNonEmpty(asset.SignedURL, asset.Source)
			source := notionasset.Source(asset.Source)
			if notionasset.NeedsProxy(download, now) {
				download = notionImageProxyURL(block, source, asset.CollectionID)
			}
			assets = append(assets, AssetSnapshot{
				BlockID:   asset.BlockID,
				PageID:    notionid.NormalizeBlockID(pageID),
				Type:      notionrecordmap.StringValue(block["type"]),
				Source:    source,
				SignedURL: download,
				Filename:  filenameFromURL(notionrecordmap.FirstNonEmpty(asset.SignedURL, asset.Source)),
			})
		}
	}
	emojis, more := customEmojiAssets(recordMap, pageID, maxCollectedAssets-len(assets), notionrecordmap.EmojiReferences(scoped), now)
	assets = append(assets, emojis...)
	total += len(emojis) + more
	return assets, total
}

// CollectionQueryBlockIDs returns the normalized block IDs of collection
// records referenced by the collection-view blocks on a page, in the order the
// queries report them.
//
// Deprecated: Use CollectAssets for ordered files from visible database rows.
func CollectionQueryBlockIDs(recordMap NormalizedRecordMap, pageID string) []string {
	return collectionQueryBlockIDs(recordMap, PageContentIDs(recordMap, pageID))
}

func collectionQueryBlockIDs(recordMap NormalizedRecordMap, contentIDs []string) []string {
	ids := []string{}
	for _, blockID := range contentIDs {
		block := recordMap.Block[blockID]
		blockType := notionrecordmap.StringValue(block["type"])
		if blockType != "collection_view" && blockType != "collection_view_page" {
			continue
		}
		fallback := blockCollectionID(recordMap, block)
		byCollection := notionrecordmap.AsMap(recordMap.CollectionQuery)
		for _, rawViewID := range notionrecordmap.AsSlice(block["view_ids"]) {
			viewID := notionid.NormalizeBlockID(rawViewID)
			if viewID == "" {
				continue
			}
			collectionID := notionrecordmap.ViewCollectionID(recordMap.CollectionView[viewID], fallback)
			viewQueries := notionrecordmap.AsMap(byCollection[notionrecordmap.RecordKey(byCollection, collectionID)])
			query := notionrecordmap.AsMap(viewQueries[viewID])
			if query == nil {
				continue
			}
			ids = append(ids, collectionQueryResultBlockIDs(query)...)
		}
	}
	return ids
}

// blockCollectionID returns the normalized ID of the collection that a database
// block shows.
func blockCollectionID(recordMap NormalizedRecordMap, block map[string]any) string {
	views := map[string]any{}
	for _, viewID := range arrayStrings(block["view_ids"]) {
		views[viewID] = recordMap.CollectionView[notionid.NormalizeBlockID(viewID)]
	}
	return notionid.NormalizeBlockID(notionrecordmap.GetBlockCollectionID(block, map[string]any{"collection_view": views}))
}

func collectionQueryResultBlockIDs(query map[string]any) []string {
	out := []string{}
	for _, rawID := range notionrecordmap.ReducerRowIDs(query) {
		if id := notionid.NormalizeBlockID(rawID); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// blockAssets returns the assets of block. It builds at most room of the files
// that the properties name and returns the number of the others as more.
func blockAssets(rm NormalizedRecordMap, scoped, block map[string]any, room int) ([]blockAsset, int) {
	properties, more := propertyFileAssets(rm, block, room)
	id := notionrecordmap.StringValue(block["id"])
	var visuals []blockAsset
	for _, visual := range notionrecordmap.Visuals(scoped, block) {
		source := notionHostedAssetSourceValue(visual.Source)
		if source == "" {
			continue
		}
		key := id + ":" + visual.Role
		signed := signedURLForBlockRole(rm, block, visual.Role)
		if visual.Role == "cover" && isPageVisual(block) {
			key = id
			signed = notionrecordmap.FirstNonEmpty(signed, signedURLForBlock(rm, block))
		}
		signed = notionrecordmap.FirstNonEmpty(signed, signedURLForSource(rm, source))
		visuals = append(visuals, blockAsset{CollectionID: visual.CollectionID, BlockID: key, Source: source, SignedURL: signed})
	}
	if isPageVisual(block) {
		return append(properties, visuals...), more
	}
	switch block["type"] {
	case "image", "file", "pdf", "video", "audio":
		source := notionHostedAssetSourceValue(notionrecordmap.FirstPropertyText(notionrecordmap.AsMap(block["properties"])["source"]))
		signed := notionrecordmap.FirstNonEmpty(signedURLForBlock(rm, block), signedURLForSource(rm, source))
		if source != "" || signed != "" {
			visuals = append(visuals, blockAsset{BlockID: id, Source: source, SignedURL: signed})
		}
	}
	return append(visuals, properties...), more
}

func isPageVisual(block map[string]any) bool {
	return block["type"] == "page" || block["type"] == "collection_view_page" || block["type"] == "collection_view"
}

func signedURLForBlock(recordMap NormalizedRecordMap, block map[string]any) string {
	id := notionrecordmap.StringValue(block["id"])
	normalized := notionid.NormalizeBlockID(id)
	compact := notionid.CompactID(id)
	for _, key := range []string{id, normalized, compact} {
		if value := recordMap.SignedURLs[key]; value != "" {
			return notionasset.DownloadURL(value)
		}
	}
	return ""
}

func signedURLForBlockRole(recordMap NormalizedRecordMap, block map[string]any, role string) string {
	id := notionrecordmap.StringValue(block["id"])
	normalized := notionid.NormalizeBlockID(id)
	compact := notionid.CompactID(id)
	for _, key := range []string{id + ":" + role, normalized + ":" + role, compact + ":" + role} {
		if value := recordMap.SignedURLs[key]; value != "" {
			return notionasset.DownloadURL(value)
		}
	}
	return ""
}

func propertyFileAssets(recordMap NormalizedRecordMap, block map[string]any, room int) (assets []blockAsset, more int) {
	properties := notionrecordmap.AsMap(block["properties"])
	if properties == nil {
		return nil, 0
	}
	keys := make([]string, 0, len(properties))
	for key := range properties {
		// The name becomes part of the key of every file of the property.
		if key == "source" || len(key) > notionid.MaxLen {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	assets = []blockAsset{}
	for _, property := range keys {
		for index, source := range richTextAssetSources(properties[property]) {
			if len(assets) >= room {
				more++
				continue
			}
			assets = append(assets, blockAsset{
				BlockID:   notionrecordmap.StringValue(block["id"]) + ":" + property + ":" + strconv.Itoa(index),
				Source:    source,
				SignedURL: notionHostedAssetSourceValue(signedURLForSource(recordMap, source)),
			})
		}
	}
	return assets, more
}

func richTextAssetSources(value any) []string {
	candidates := []string{}
	for _, rawPart := range notionrecordmap.AsSlice(value) {
		part := notionrecordmap.AsSlice(rawPart)
		if len(part) == 0 || notionrecordmap.Suggested(part) {
			continue
		}
		if text, ok := part[0].(string); ok {
			candidates = append(candidates, text)
		}
		decorations := []any{}
		if len(part) > 1 {
			decorations = notionrecordmap.AsSlice(part[1])
		}
		for _, rawDecoration := range decorations {
			decoration := notionrecordmap.AsSlice(rawDecoration)
			if len(decoration) < 2 {
				continue
			}
			if notionrecordmap.StringValue(decoration[0]) == "a" {
				if href, ok := decoration[1].(string); ok {
					candidates = append(candidates, href)
				}
			} else if notionrecordmap.StringValue(decoration[0]) == "lm" {
				linkMention := notionrecordmap.AsMap(decoration[1])
				candidates = append(candidates, notionrecordmap.StringValue(linkMention["icon_url"]))
				candidates = append(candidates, notionrecordmap.StringValue(linkMention["thumbnail_url"]))
			}
		}
	}
	out := []string{}
	seen := map[string]struct{}{}
	for _, candidate := range candidates {
		for raw := range strings.SplitSeq(candidate, ",") {
			source := notionHostedAssetSourceValue(raw)
			if source == "" {
				continue
			}
			if _, ok := seen[source]; ok {
				continue
			}
			if len(out) == maxAssetSourcesPerValue {
				return out
			}
			seen[source] = struct{}{}
			out = append(out, source)
		}
	}
	return out
}

func customEmojiAssets(recordMap NormalizedRecordMap, pageID string, room int, refs map[string]string, now time.Time) (assets []AssetSnapshot, more int) {
	assets = []AssetSnapshot{}
	keys := make([]string, 0, len(refs))
	for id := range refs {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		source := notionHostedAssetSourceValue(recordMap.CustomEmojis[id])
		if source == "" {
			continue
		}
		if len(assets) >= room {
			more++
			continue
		}
		signedURL := notionrecordmap.FirstNonEmpty(notionHostedAssetSourceValue(signedURLForSource(recordMap, source)), source)
		source = notionasset.Source(source)
		if notionasset.NeedsProxy(signedURL, now) {
			signedURL = notionImageProxyURL(recordMap.Block[notionid.NormalizeBlockID(pageID)], source, "")
		}
		assets = append(assets, AssetSnapshot{
			BlockID:   "custom_emoji:" + id,
			PageID:    notionid.NormalizeBlockID(pageID),
			Type:      "custom_emoji",
			Source:    source,
			SignedURL: signedURL,
			Filename:  filenameFromURL(notionrecordmap.FirstNonEmpty(signedURL, source)),
		})
	}
	return assets, more
}

func signedURLForSource(recordMap NormalizedRecordMap, source string) string {
	if value := recordMap.SignedURLs[source]; value != "" {
		return notionasset.DownloadURL(value)
	}
	return notionasset.DownloadURL(recordMap.SignedURLs[notionid.NormalizeBlockID(source)])
}

func notionHostedAssetSourceValue(value any) string {
	raw, ok := value.(string)
	if !ok {
		return ""
	}
	if strings.HasPrefix(raw, "/images/") || strings.HasPrefix(raw, "/icons/") {
		return notionasset.Origin + raw
	}
	if strings.HasPrefix(raw, "attachment:") {
		return notionasset.Source(raw)
	}
	return notionasset.DownloadURL(raw)
}

func notionImageProxyURL(block map[string]any, source, collectionID string) string {
	source = notionasset.Source(source)
	if source == "" {
		return ""
	}
	table, id := "block", notionid.NormalizeBlockID(block["id"])
	if collectionID != "" {
		table, id = "collection", notionid.NormalizeBlockID(collectionID)
	}
	if id == "" {
		return ""
	}
	encodedSource := strings.ReplaceAll(url.QueryEscape(source), "+", "%20")
	out := notionasset.Origin + "/image/" + encodedSource + "?table=" + table + "&id=" + url.QueryEscape(id)
	if spaceID := notionrecordmap.IDValue(block["space_id"]); spaceID != "" {
		out += "&spaceId=" + url.QueryEscape(spaceID)
	}
	out += "&cache=v2"
	return out
}

func filenameFromURL(value string) string {
	return proxyFilename(value, 0)
}

func proxyFilename(value string, depth int) string {
	if depth > notionasset.MaxProxyDepth {
		return ""
	}
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "attachment:") {
		_, name, _ := strings.Cut(strings.TrimPrefix(value, "attachment:"), ":")
		return decodeURLComponent(notionrecordmap.FirstNonEmpty(name, strings.TrimPrefix(value, "attachment:")))
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	if notionasset.IsHost(parsed.Hostname()) && strings.HasPrefix(parsed.EscapedPath(), "/image/") {
		target := decodeURLComponent(strings.TrimPrefix(parsed.EscapedPath(), "/image/"))
		if target != "" && target != value {
			return proxyFilename(target, depth+1)
		}
	}
	return decodeURLComponent(path.Base(parsed.EscapedPath()))
}

func decodeURLComponent(value string) string {
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

func asTable(records map[string]map[string]any) map[string]any {
	table := make(map[string]any, len(records))
	for key, record := range records {
		table[key] = record
	}
	return table
}
