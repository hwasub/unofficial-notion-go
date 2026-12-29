package notionrecordmap

import (
	"maps"
	"sort"
	"strings"
)

// PageAssets returns a shallow copy for signing and discovery, with only
// displayed blocks, query rows, card images and linked page icons. Each
// returned key is present once, in page order followed by row order.
func PageAssets(recordMap map[string]any, root string) (map[string]any, []string) {
	page := WalkPage(recordMap, root)
	blocks := AsMap(recordMap["block"])
	visible := map[string]any{}
	var ids []string
	add := func(id string, iconOnly bool) {
		key := RecordKey(blocks, id)
		block := GetBlockValue(blocks[key])
		if block == nil {
			return
		}
		if visible[key] != nil {
			if iconOnly {
				return
			}
		} else {
			ids = append(ids, key)
		}
		if iconOnly {
			visible[key] = map[string]any{
				"id": block["id"], "type": block["type"], "space_id": block["space_id"],
				"collection_id": GetBlockCollectionID(block, recordMap), "icon_only": true,
				"format":     map[string]any{"page_icon": AsMap(block["format"])["page_icon"]},
				"properties": map[string]any{"title": linkedTitleMentions(block)},
			}
		} else {
			visible[key] = blocks[key]
		}
	}
	for i, id := range page.Content {
		block := GetBlockValue(blocks[id])
		add(id, i > 0 && (block["type"] == "page" || block["type"] == "collection_view_page" || block["type"] == "collection_view"))
		if i == 0 && block["parent_table"] == "collection" {
			copy := maps.Clone(block)
			copy["properties"] = pageFields(recordMap, block)
			visible[id] = copy
		}
	}
	queries := AsMap(recordMap["collection_query"])
	views := AsMap(recordMap["collection_view"])
	seenViews := map[[2]string]bool{}
	seenCovers := map[string]bool{}
	rowFields := map[string]map[string]any{}
	rowCovers := map[string]bool{}
	var people []string
	for _, id := range page.Content {
		block := GetBlockValue(blocks[id])
		if block["type"] != "collection_view" && block["type"] != "collection_view_page" {
			continue
		}
		fallback := GetBlockCollectionID(block, recordMap)
		for _, rawView := range AsSlice(block["view_ids"]) {
			view := GetBlockValue(views[RecordKey(views, IDValue(rawView))])
			cid := ViewCollectionID(view, fallback)
			byView := AsMap(queries[RecordKey(queries, cid)])
			viewID := RecordKey(byView, IDValue(rawView))
			if DatabaseDenied(recordMap, cid, viewID) {
				continue
			}
			key := [2]string{cid, viewID}
			if seenViews[key] {
				continue
			}
			seenViews[key] = true
			coll := collectionRecord(recordMap, cid)
			cover := PageContentCoverView(view)
			fields, all := assetProperties(view, coll)
			query := AsMap(byView[viewID])
			hidden := hiddenGroupKeys(view, query)
			for key := range query {
				if id, ok := strings.CutPrefix(key, "results:person:"); ok && !hidden[key] && id != "uncategorized" {
					people = append(people, id)
				}
			}
			for _, rowID := range reducerRowIDs(query, hidden) {
				rowID = RecordKey(blocks, rowID)
				row := GetBlockValue(blocks[rowID])
				if row == nil || rowID == RecordKey(blocks, root) {
					continue
				}
				if rowFields[rowID] == nil {
					add(rowID, false)
					rowFields[rowID] = map[string]any{}
					copy := maps.Clone(row)
					copy["properties"] = rowFields[rowID]
					visible[rowID] = copy
				}
				switch view["type"] {
				case "table", "list", "calendar", "timeline":
				default:
					rowCovers[rowID] = true
				}
				for property, value := range AsMap(row["properties"]) {
					if fields[property] || all && AsMap(coll["schema"])[property] != nil {
						rowFields[rowID][property] = value
					}
				}
				if cover && !seenCovers[rowID] {
					seenCovers[rowID] = true
					if image := firstCoverImage(blocks, rowID); image != "" {
						add(image, false)
					}
				}
			}
		}
	}
	// A row can belong to several views. Keep its cover if any draws it.
	for id := range rowFields {
		if !rowCovers[id] {
			row := AsMap(visible[id])
			if format := AsMap(row["format"]); format["page_cover"] != nil {
				copy := maps.Clone(format)
				delete(copy, "page_cover")
				row["format"] = copy
			}
		}
	}
	for _, id := range page.All {
		if GetBlockValue(blocks[id])["type"] == "page" {
			add(id, true)
		}
	}
	// Relations are links, so only their already loaded icons are needed.
	for _, id := range ids {
		fields := rowFields[id]
		if len(fields) == 0 {
			continue
		}
		names := MapKeys(fields)
		sort.Strings(names)
		for _, name := range names {
			for _, target := range richTextPointers(fields[name], "p") {
				page := GetBlockValue(blocks[RecordKey(blocks, target)])
				if page["type"] == "page" || page["type"] == "collection_view_page" {
					add(target, true)
				}
			}
		}
	}
	scoped := maps.Clone(recordMap)
	scoped["block"] = visible
	scoped["group_people"] = people
	return scoped, ids
}

func assetProperties(view, coll map[string]any) (map[string]bool, bool) {
	kind := StringValue(view["type"])
	format := AsMap(view["format"])
	specs, all := ViewProperties(kind, format)
	fields := map[string]bool{}
	for _, spec := range specs {
		id := IDValue(spec["property"])
		if AsMap(coll["schema"])[id] != nil {
			fields[id] = true
		}
	}
	if kind != "table" || len(fields) == 0 {
		fields["title"] = true
	}
	if kind == "gallery" || kind == "board" {
		cover := AsMap(format[kind+"_cover"])
		if cover["type"] == "property" {
			fields[IDValue(cover["property"])] = true
		}
	}
	return fields, all
}

// PageContentCoverView reports whether a card uses an image from the row body.
func PageContentCoverView(view map[string]any) bool {
	format := AsMap(view["format"])
	var cover map[string]any
	switch StringValue(view["type"]) {
	case "gallery":
		cover = AsMap(format["gallery_cover"])
	case "board":
		cover = AsMap(format["board_cover"])
	default:
		return false
	}
	switch StringValue(cover["type"]) {
	case "page_content", "page_content_first":
		return true
	default:
		return false
	}
}

// Visual identifies an image in a block's format or its backing collection.
type Visual struct {
	Role         string // asset key suffix
	Source       string // original image address
	CollectionID string // permission record for collection artwork only
}

// Visuals supplies the same roles and sources for signing and asset discovery.
func Visuals(rm, block map[string]any) []Visual {
	format := AsMap(block["format"])
	var out []Visual
	add := func(role string, raw any, cid string) {
		if source, ok := raw.(string); ok && source != "" {
			out = append(out, Visual{Role: role, Source: source, CollectionID: cid})
		}
	}
	switch block["type"] {
	case "page", "collection_view_page", "collection_view":
		cid := GetBlockCollectionID(block, rm)
		collections := AsMap(rm["collection"])
		collection := GetBlockValue(collections[RecordKey(collections, cid)])
		for _, role := range []string{"cover", "icon"} {
			if role == "cover" && block["icon_only"] == true {
				continue
			}
			if value, _ := format["page_"+role].(string); value != "" {
				add(role, value, "")
			} else if block["type"] != "page" {
				add(role, collection[role], cid)
			}
		}
	case "callout":
		add("icon", format["page_icon"], "")
	case "bookmark", "embed", "external_object_instance":
		add("icon", format["bookmark_icon"], "")
		add("cover", format["bookmark_cover"], "")
	case "drive":
		props := AsMap(format["drive_properties"])
		add("drive-thumbnail", props["thumbnail"], "")
		add("drive-icon", props["icon"], "")
	}
	return out
}

// A linked page displays user and emoji mentions from its title. Other
// properties and files on that page do not belong to the current page.
func linkedTitleMentions(block map[string]any) []any {
	var parts []any
	for _, item := range AsSlice(AsMap(block["properties"])["title"]) {
		part := AsSlice(item)
		if len(part) < 2 {
			continue
		}
		for _, raw := range AsSlice(part[1]) {
			decoration := AsSlice(raw)
			if len(decoration) > 1 && (decoration[0] == "ce" || decoration[0] == "u") {
				parts = append(parts, []any{"", []any{raw}})
			}
		}
	}
	return parts
}

// Match the renderer's bounded depth-first search through loaded row content.
func firstCoverImage(blocks map[string]any, row string) string {
	seen := map[string]bool{}
	remaining := 1024
	var visit func(string) string
	visit = func(id string) string {
		key := RecordKey(blocks, id)
		if seen[key] {
			return ""
		}
		block := GetBlockValue(blocks[key])
		if block == nil {
			return ""
		}
		seen[key] = true
		if block["type"] == "image" {
			return key
		}
		for _, child := range AsSlice(block["content"]) {
			if len(seen) >= 128 || remaining <= 0 {
				return ""
			}
			remaining--
			if result := visit(IDValue(child)); result != "" {
				return result
			}
		}
		return ""
	}
	return visit(row)
}
