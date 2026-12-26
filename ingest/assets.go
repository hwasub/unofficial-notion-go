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
	BlockID   string
	Source    string
	SignedURL string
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
// (following collection-query result order for collection views), then any
// remaining blocks by ID, then custom emojis. Only Notion-hosted sources are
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
	seen := map[string]struct{}{}
	orderedBlocks := []map[string]any{}
	addBlock := func(block map[string]any) {
		if block == nil {
			return
		}
		id := notionrecordmap.StringValue(block["id"])
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		orderedBlocks = append(orderedBlocks, block)
	}
	contentIDs := PageContentIDs(recordMap, pageID)
	for _, id := range contentIDs {
		addBlock(blocks[id])
	}
	collectionOrder := collectionQueryBlockIDs(recordMap, contentIDs)
	collectionOrderSet := map[string]struct{}{}
	for _, id := range collectionOrder {
		collectionOrderSet[id] = struct{}{}
	}
	collectionOrderEmitted := false
	keys := make([]string, 0, len(blocks))
	for key := range blocks {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, ok := collectionOrderSet[key]; ok {
			if !collectionOrderEmitted {
				for _, id := range collectionOrder {
					addBlock(blocks[id])
				}
				collectionOrderEmitted = true
			}
			continue
		}
		addBlock(blocks[key])
	}

	assets = []AssetSnapshot{}
	for _, block := range orderedBlocks {
		found, more := blockAssets(recordMap, block, maxCollectedAssets-len(assets))
		total += more
		for _, asset := range found {
			if asset.Source == "" && asset.SignedURL == "" {
				continue
			}
			total++
			if len(assets) >= maxCollectedAssets {
				continue
			}
			assets = append(assets, AssetSnapshot{
				BlockID:   asset.BlockID,
				PageID:    notionid.NormalizeBlockID(pageID),
				Type:      notionrecordmap.StringValue(block["type"]),
				Source:    asset.Source,
				SignedURL: notionrecordmap.FirstNonEmpty(asset.SignedURL, asset.Source),
				Filename:  filenameFromURL(notionrecordmap.FirstNonEmpty(asset.SignedURL, asset.Source)),
			})
		}
	}
	emojis, more := customEmojiAssets(recordMap, pageID, maxCollectedAssets-len(assets))
	assets = append(assets, emojis...)
	total += len(emojis) + more
	now := time.Now()
	for i := range assets {
		assets[i].Source = notionasset.Source(assets[i].Source)
		if assets[i].SignedURL == "" || strings.HasPrefix(assets[i].SignedURL, "attachment:") || notionasset.Expired(assets[i].SignedURL, now) {
			blockID := strings.SplitN(assets[i].BlockID, ":", 2)[0]
			if assets[i].Type == "custom_emoji" {
				blockID = assets[i].PageID
			}
			assets[i].SignedURL = notionImageProxyURL(blocks[blockID], assets[i].Source)
		}
	}
	return assets, total
}

// CollectionQueryBlockIDs returns the normalized block IDs of collection
// records referenced by the collection-view blocks on a page, in the order the
// queries report them. It is used to order collection rows consistently when
// collecting assets.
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
		collectionID := blockCollectionID(recordMap, block)
		if collectionID == "" {
			continue
		}
		byCollection := notionrecordmap.AsMap(recordMap.CollectionQuery)
		viewQueries := notionrecordmap.AsMap(byCollection[collectionID])
		if viewQueries == nil {
			continue
		}
		for _, rawViewID := range notionrecordmap.AsSlice(block["view_ids"]) {
			viewID := notionid.NormalizeBlockID(rawViewID)
			if viewID == "" {
				continue
			}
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
func blockAssets(recordMap NormalizedRecordMap, block map[string]any, room int) (assets []blockAsset, more int) {
	propertyAssets, more := propertyFileAssets(recordMap, block, room)
	return blockAssetsWith(recordMap, block, propertyAssets), more
}

func blockAssetsWith(recordMap NormalizedRecordMap, block map[string]any, propertyAssets []blockAsset) []blockAsset {
	blockType := notionrecordmap.StringValue(block["type"])
	switch blockType {
	case "page":
		assets := append([]blockAsset{}, propertyAssets...)
		format := notionrecordmap.AsMap(block["format"])
		if cover := notionHostedAssetSourceValue(format["page_cover"]); cover != "" {
			assets = append(assets, blockAsset{
				BlockID:   notionrecordmap.StringValue(block["id"]),
				Source:    cover,
				SignedURL: notionasset.DownloadURL(signedURLForBlock(recordMap, block)),
			})
		}
		if icon := notionHostedAssetSourceValue(format["page_icon"]); icon != "" {
			assets = append(assets, blockAsset{
				BlockID:   notionrecordmap.StringValue(block["id"]) + ":icon",
				Source:    icon,
				SignedURL: notionrecordmap.FirstNonEmpty(notionasset.DownloadURL(signedURLForBlockRole(recordMap, block, "icon")), notionImageProxyURL(block, icon)),
			})
		}
		return assets
	case "callout":
		return append(roleVisualAssets(recordMap, block, []roleVisualAsset{{FormatKey: "page_icon", Role: "icon"}}), propertyAssets...)
	case "bookmark", "embed", "external_object_instance":
		return append(roleVisualAssets(recordMap, block, []roleVisualAsset{
			{FormatKey: "bookmark_icon", Role: "icon"},
			{FormatKey: "bookmark_cover", Role: "cover"},
		}), propertyAssets...)
	}
	switch blockType {
	case "image", "file", "pdf", "video", "audio":
	default:
		return propertyAssets
	}
	properties := notionrecordmap.AsMap(block["properties"])
	source := notionHostedAssetSourceValue(notionrecordmap.FirstPropertyText(properties["source"]))
	signedURL := notionHostedAssetSourceValue(signedURLForBlock(recordMap, block))
	if source == "" && signedURL == "" {
		return propertyAssets
	}
	return append([]blockAsset{{BlockID: notionrecordmap.StringValue(block["id"]), Source: source, SignedURL: signedURL}}, propertyAssets...)
}

type roleVisualAsset struct {
	FormatKey string
	Role      string
}

func roleVisualAssets(recordMap NormalizedRecordMap, block map[string]any, roles []roleVisualAsset) []blockAsset {
	format := notionrecordmap.AsMap(block["format"])
	assets := []blockAsset{}
	for _, role := range roles {
		source := notionHostedAssetSourceValue(format[role.FormatKey])
		if source == "" {
			continue
		}
		assets = append(assets, blockAsset{
			BlockID: notionrecordmap.StringValue(block["id"]) + ":" + role.Role,
			Source:  source,
			SignedURL: notionrecordmap.FirstNonEmpty(
				notionHostedAssetSourceValue(signedURLForBlockRole(recordMap, block, role.Role)),
				notionHostedAssetSourceValue(signedURLForSource(recordMap, source)),
				notionImageProxyURL(block, source),
			),
		})
	}
	return assets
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
		if len(part) == 0 {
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

func customEmojiAssets(recordMap NormalizedRecordMap, pageID string, room int) (assets []AssetSnapshot, more int) {
	assets = []AssetSnapshot{}
	keys := make([]string, 0, len(recordMap.CustomEmojis))
	for id := range recordMap.CustomEmojis {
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

func notionImageProxyURL(block map[string]any, source string) string {
	source = notionasset.Source(source)
	if source == "" {
		return ""
	}
	id := notionid.NormalizeBlockID(block["id"])
	if id == "" {
		return ""
	}
	encodedSource := strings.ReplaceAll(url.QueryEscape(source), "+", "%20")
	out := notionasset.Origin + "/image/" + encodedSource + "?table=block&id=" + url.QueryEscape(id)
	if spaceID := notionrecordmap.IDValue(block["space_id"]); spaceID != "" {
		out += "&spaceId=" + url.QueryEscape(spaceID)
	}
	out += "&cache=v2"
	return out
}

func filenameFromURL(value string) string {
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
			return filenameFromURL(target)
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
