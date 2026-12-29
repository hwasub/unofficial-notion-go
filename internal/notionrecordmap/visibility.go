package notionrecordmap

import (
	"maps"
	"strings"
)

// LinkChildDatabases keeps a child database's identity for its title and icon,
// but detaches its views before any query or repair pass. An inline instance
// of the same view continues to own its rows.
func LinkChildDatabases(rm map[string]any, root string, prune bool) {
	blocks := AsMap(rm["block"])
	page := WalkPage(rm, root)
	linked := map[string]bool{}
	inline := map[string]bool{}
	keep := map[string]bool{}
	for _, id := range page.All {
		keep[id] = true
	}
	for i, id := range page.Content {
		b := GetBlockValue(blocks[id])
		if b["type"] != "collection_view_page" && b["type"] != "collection_view" {
			continue
		}
		cid := GetBlockCollectionID(b, rm)
		sources := inline
		if i > 0 && b["type"] == "collection_view_page" {
			sources = linked
		}
		if cid != "" {
			sources[cid] = true
		}
		views := AsMap(rm["collection_view"])
		for _, raw := range AsSlice(b["view_ids"]) {
			view := GetBlockValue(views[RecordKey(views, IDValue(raw))])
			if source := ViewCollectionID(view, ""); source != "" {
				sources[source] = true
			}
		}
		if i == 0 || b["type"] != "collection_view_page" {
			continue
		}
		b["link_only"] = true
		if cid == "" {
			continue
		}
		b["collection_id"] = cid
		delete(b, "view_ids")
	}
	if !prune || len(linked) == 0 {
		return
	}
	queries := AsMap(rm["collection_query"])
	keepRelationTargets(rm, inline, keep)
	for cid := range linked {
		if inline[cid] {
			continue
		}
		key := RecordKey(queries, cid)
		for _, q := range AsMap(queries[key]) {
			for _, row := range ReducerRowIDs(AsMap(q)) {
				k := RecordKey(blocks, row)
				if !keep[k] {
					delete(blocks, k)
				}
			}
		}
		delete(queries, key)
	}
	for id, raw := range blocks {
		if keep[id] {
			continue
		}
		b := GetBlockValue(raw)
		cid := IDValue(b["parent_id"])
		if b["parent_table"] == "collection" && linked[cid] && !inline[cid] {
			delete(blocks, id)
		}
	}
}

// Only keep targets already delivered alongside visible rows. A rollup
// can use a relation that the view does not display as its own column.
func keepRelationTargets(rm map[string]any, inline, keep map[string]bool) {
	blocks, views, queries := AsMap(rm["block"]), AsMap(rm["collection_view"]), AsMap(rm["collection_query"])
	for cid := range inline {
		coll := collectionRecord(rm, cid)
		schema := AsMap(coll["schema"])
		for vid, raw := range AsMap(queries[RecordKey(queries, cid)]) {
			if DatabaseDenied(rm, cid, vid) {
				continue
			}
			view := GetBlockValue(views[RecordKey(views, vid)])
			fields, all := assetProperties(view, coll)
			relations := map[string]bool{}
			for name, rawField := range schema {
				if !all && !fields[name] {
					continue
				}
				field := AsMap(rawField)
				switch field["type"] {
				case "relation":
					relations[name] = true
				case "rollup":
					relations[IDValue(field["relation_property"])] = true
				}
			}
			if len(relations) == 0 {
				continue
			}
			for _, id := range GroupRowIDs(view, AsMap(raw)) {
				row := GetBlockValue(blocks[RecordKey(blocks, id)])
				for name, value := range AsMap(row["properties"]) {
					if !relations[name] {
						continue
					}
					for _, target := range richTextPointers(value, "p") {
						keep[RecordKey(blocks, target)] = true
					}
				}
			}
		}
	}
}

// ViewProperties returns the visible property specifications in view order.
// Only tables default to all properties when there is no saved list.
func ViewProperties(kind string, format map[string]any) (specs []map[string]any, all bool) {
	raw := AsSlice(format[kind+"_properties"])
	for _, item := range raw {
		spec := AsMap(item)
		if spec["visible"] != false && IDValue(spec["property"]) != "" {
			specs = append(specs, spec)
		}
	}
	return specs, kind == "table" && len(raw) == 0
}

// PageProperties returns the configured order and visibility of row fields.
func PageProperties(format map[string]any) (order []string, hidden map[string]bool) {
	hidden = map[string]bool{}
	for _, key := range []string{"collection_page_properties", "property_visibility"} {
		for _, raw := range AsSlice(format[key]) {
			prop := AsMap(raw)
			id := IDValue(prop["property"])
			if key == "collection_page_properties" {
				order = append(order, id)
			}
			switch prop["visibility"] {
			case "hide":
				hidden[id] = true
			case "show", "hide_if_empty":
				hidden[id] = false
			default:
				if prop["hidden"] == true || prop["visible"] == false {
					hidden[id] = true
				}
			}
		}
	}
	return order, hidden
}

func pageFields(rm, b map[string]any) map[string]any {
	props := AsMap(b["properties"])
	if b["parent_table"] != "collection" {
		return props
	}
	c := collectionRecord(rm, IDValue(b["parent_id"]))
	if c == nil {
		return map[string]any{"title": props["title"]}
	}
	_, hidden := PageProperties(AsMap(c["format"]))
	if len(hidden) == 0 {
		return props
	}
	props = maps.Clone(props)
	for id, skip := range hidden {
		if skip && id != "title" {
			delete(props, id)
		}
	}
	return props
}

func collectionRecord(rm map[string]any, id string) map[string]any {
	table := AsMap(rm["collection"])
	return GetBlockValue(table[RecordKey(table, id)])
}

func groupBy(kind string, format, query, query2 map[string]any) map[string]any {
	if kind == "calendar" || kind == "timeline" {
		return nil
	}
	by := format["collection_group_by"]
	if kind == "board" && format["board_columns_by"] != nil {
		by = format["board_columns_by"]
	}
	for _, raw := range []any{by, query2["group_by"], query["group_by"], format["group_by"]} {
		spec := AsMap(raw)
		field := FirstNonEmpty(IDValue(spec["property"]), IDValue(spec["property_id"]), IDValue(spec["id"]))
		if key, ok := raw.(string); ok {
			field = IDValue(key)
		}
		if field != "" && !strings.EqualFold(field, "none") {
			if spec["property"] == field {
				return spec
			}
			return map[string]any{"property": field, "sort": map[string]any{"type": "manual"}}
		}
	}
	if kind == "board" {
		for _, raw := range ListedGroups(kind, format) {
			if id := IDValue(AsMap(raw)["property"]); id != "" {
				return map[string]any{"property": id, "sort": map[string]any{"type": "manual"}}
			}
		}
	}
	if len(AsSlice(format["collection_groups"])) == 0 {
		return AsMap(format["board_columns_by"])
	}
	return nil
}

func GroupProperty(kind string, format, query, query2 map[string]any) string {
	return IDValue(groupBy(kind, format, query, query2)["property"])
}

// QueryRows selects the rows needed for hydration and card imagery.
func QueryRows(rm map[string]any, cid, vid string, query map[string]any) []string {
	if DatabaseDenied(rm, cid, vid) {
		return nil
	}
	views := AsMap(rm["collection_view"])
	view := GetBlockValue(views[RecordKey(views, vid)])
	return GroupRowIDs(view, query)
}

func GroupRowIDs(view, query map[string]any) []string {
	return reducerRowIDs(query, hiddenGroupKeys(view, query))
}

func hiddenGroupKeys(view, query map[string]any) map[string]bool {
	kind := StringValue(view["type"])
	key := kind + "_groups"
	if kind == "board" {
		key = "board_columns"
	}
	listed := ListedGroups(kind, AsMap(view["format"]))
	reported := AsSlice(AsMap(query[key])["results"])
	return HiddenGroups(listed, reported)
}

func DropHiddenRows(rm map[string]any, visible []string) {
	blocks, views, queries := AsMap(rm["block"]), AsMap(rm["collection_view"]), AsMap(rm["collection_query"])
	restricted := map[string]bool{}
	keep := map[string]bool{}
	for cid, byView := range queries {
		for vid, raw := range AsMap(byView) {
			view := GetBlockValue(views[RecordKey(views, vid)])
			query := AsMap(raw)
			hidden := hiddenGroupKeys(view, query)
			for _, hide := range hidden {
				if hide && ViewGrouping(view) != nil {
					restricted[cid] = true
					break
				}
			}
			for key := range query {
				if id, ok := strings.CutPrefix(key, "results:relation:"); ok && !hidden[key] {
					keep[RecordKey(blocks, id)] = true
				}
			}
		}
	}
	if len(restricted) == 0 {
		return
	}
	for _, id := range visible {
		keep[id] = true
		for _, value := range AsMap(GetBlockValue(blocks[id])["properties"]) {
			for _, ref := range richTextPointers(value, "p") {
				keep[RecordKey(blocks, ref)] = true
			}
		}
	}
	for id, raw := range blocks {
		if keep[id] {
			continue
		}
		row := GetBlockValue(raw)
		if row["type"] == "page" && row["parent_table"] == "collection" && restricted[RecordKey(queries, IDValue(row["parent_id"]))] {
			delete(blocks, id)
		}
	}
}
