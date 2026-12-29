package ingest

import (
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

var scrubKeys = map[string]struct{}{
	"crdt_data":               {},
	"crdt_format_version":     {},
	"__proto__":               {},
	"constructor":             {},
	"permissions":             {},
	"version":                 {},
	"prototype":               {},
	"created_by":              {},
	"block_locked_by":         {},
	"created_attribution":     {},
	"last_edited_attribution": {},
	"created_by_id":           {},
	"last_edited_by":          {},
	"last_edited_by_id":       {},
	"notion_user":             {},
	"discussions":             {},
	"comments":                {},
	"file_upload":             {},
	"copied_from_pointer":     {},
	"created_by_table":        {},
	"last_edited_by_table":    {},
}

// NormalizeRecordMap converts a raw Notion record map into a NormalizedRecordMap:
// it unboxes and re-keys records by normalized block ID, scrubs sensitive and
// volatile fields, prunes blocks missing a type or ID, and normalizes
// automations, custom emojis, and signed URLs. It accepts any shape and treats
// a nil or non-map input as empty.
func NormalizeRecordMap(recordMap any) NormalizedRecordMap {
	source := notionrecordmap.AsMap(recordMap)
	if source == nil {
		source = map[string]any{}
	}
	collections := normalizeMap(source["collection"])
	views := normalizeMap(source["collection_view"])
	query := Scrub(defaultMap(source["collection_query"]))
	access := map[string]any{"block": source["block"], "collection": asTable(collections), "collection_view": asTable(views), "collection_query": query}
	for id := range notionrecordmap.DeniedViews(access) {
		key := notionid.NormalizeBlockID(id)
		if view := views[key]; view != nil {
			clear(view)
			view["id"], view["role"] = key, "none"
		}
	}
	notionrecordmap.DropDeniedQueries(access)
	return NormalizedRecordMap{
		Block:            pruneDanglingBlocks(normalizeMap(source["block"])),
		Collection:       collections,
		CollectionView:   views,
		CollectionQuery:  query,
		Automation:       normalizeAutomationMap(source["automation"]),
		AutomationAction: normalizeAutomationActionMap(source["automation_action"]),
		CustomEmojis:     normalizeCustomEmojis(source["custom_emojis"], source["custom_emoji"]),
		NotionUser:       normalizeNotionUsers(source["notion_user"]),
		SignedURLs:       normalizeSignedURLs(source["signed_urls"]),
	}
}

// Scrub returns a deep copy of value with disallowed keys removed from every
// nested map. It drops prototype-pollution keys and sensitive or volatile
// Notion fields, including CRDT editing data.
// Slices are recursed into and scalar values are returned unchanged.
//
// Deprecated: Use NormalizeRecordMap to scrub and normalize a record map.
func Scrub(value any) any {
	switch typed := value.(type) {
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = Scrub(child)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if _, drop := scrubKeys[key]; drop {
				continue
			}
			out[key] = Scrub(child)
		}
		return out
	default:
		return value
	}
}

func normalizeMap(value any) map[string]map[string]any {
	records := normalizedRecords(value)
	for id, record := range records {
		scrubbed := notionrecordmap.AsMap(Scrub(record))
		scrubbed["id"] = id
		records[id] = scrubbed
	}
	return records
}

func normalizedRecords(value any) map[string]map[string]any {
	out := map[string]map[string]any{}
	source := notionrecordmap.AsMap(value)
	if source == nil {
		return out
	}
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, id := range keys {
		entry := source[id]
		key := notionid.Short(notionid.NormalizeBlockID(id))
		if notionrecordmap.AccessDenied(entry) {
			if key != "" {
				out[key] = map[string]any{"id": key, "role": "none"}
			}
			continue
		}
		unboxed := notionrecordmap.AsMap(notionrecordmap.Unbox(entry))
		if unboxed == nil {
			continue
		}
		// A record is known by its ID everywhere, so text that is too long to be
		// one would be repeated for every file and link of the record.
		normalizedID := notionid.Short(notionid.NormalizeBlockID(firstValue(unboxed["id"], id)))
		if strings.TrimSpace(normalizedID) != "" && !notionrecordmap.AccessDenied(out[normalizedID]) {
			out[normalizedID] = unboxed
		}
	}
	return out
}

// normalizeNotionUsers keeps only the ID and display name of each referenced
// user. Upstream user records also carry the email address, profile photo, and
// account state, none of which a rendered page needs or may publish.
func normalizeNotionUsers(value any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for normalizedID, user := range normalizedRecords(value) {
		name := strings.TrimSpace(notionrecordmap.StringValue(user["name"]))
		if name == "" {
			continue
		}
		out[normalizedID] = map[string]any{"id": normalizedID, "name": name}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeAutomationMap(value any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for normalizedID, value := range normalizedRecords(value) {
		if notionrecordmap.AccessDenied(value) {
			continue
		}
		actionIDs := []any{}
		for _, raw := range notionrecordmap.AsSlice(value["action_ids"]) {
			if id := notionid.NormalizeBlockID(raw); id != "" {
				actionIDs = append(actionIDs, id)
			}
		}
		normalized := map[string]any{"id": normalizedID, "action_ids": actionIDs}
		properties := notionrecordmap.AsMap(value["properties"])
		normalizedProperties := map[string]any{}
		if name := notionrecordmap.StringValue(properties["name"]); name != "" {
			normalizedProperties["name"] = name
		}
		if icon := notionrecordmap.StringValue(properties["icon"]); icon != "" {
			normalizedProperties["icon"] = icon
		}
		if len(normalizedProperties) > 0 {
			normalized["properties"] = normalizedProperties
		}
		if trigger := notionrecordmap.AsMap(value["trigger"]); trigger != nil {
			if triggerType := notionrecordmap.StringValue(trigger["type"]); triggerType != "" {
				normalized["trigger"] = map[string]any{"type": triggerType}
			}
		}
		out[normalizedID] = normalized
	}
	return out
}

func normalizeAutomationActionMap(value any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for normalizedID, value := range normalizedRecords(value) {
		if notionrecordmap.AccessDenied(value) {
			continue
		}
		actionType := notionrecordmap.StringValue(value["type"])
		if actionType == "" {
			continue
		}
		normalized := map[string]any{"id": normalizedID, "type": actionType}
		if actionType == "open_page" {
			if config := normalizeOpenPageActionConfig(value["config"]); config != nil {
				normalized["config"] = config
			}
		}
		out[normalizedID] = normalized
	}
	return out
}

func normalizeOpenPageActionConfig(value any) map[string]any {
	config := notionrecordmap.AsMap(value)
	if config == nil {
		return nil
	}
	target := notionrecordmap.AsMap(config["target"])
	if target == nil {
		return nil
	}
	switch notionrecordmap.StringValue(target["type"]) {
	case "url":
		if rawURL := notionrecordmap.StringValue(target["url"]); rawURL != "" {
			return map[string]any{"target": map[string]any{"type": "url", "url": rawURL}}
		}
	case "page":
		if pageID := notionid.NormalizeBlockID(target["pageId"]); pageID != "" {
			return map[string]any{"target": map[string]any{"type": "page", "pageId": pageID}}
		}
	}
	return nil
}

func normalizeSignedURLs(value any) map[string]string {
	out := map[string]string{}
	source := notionrecordmap.AsMap(value)
	if source == nil {
		return out
	}
	// Sorted so that keys normalizing to the same asset key resolve the same
	// way on every run.
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if signed, ok := source[id].(string); ok {
			out[notionrecordmap.NormalizeAssetKey(id)] = signed
		}
	}
	return out
}

func normalizeCustomEmojis(value, records any) map[string]string {
	out := map[string]string{}
	source := notionrecordmap.AsMap(value)
	emoji := normalizedRecords(records)
	for id, entry := range emoji {
		if raw, ok := entry["url"].(string); ok && strings.TrimSpace(raw) != "" {
			out[id] = strings.TrimSpace(raw)
		}
	}
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if _, drop := scrubKeys[id]; drop {
			continue
		}
		normalizedID := notionid.NormalizeBlockID(id)
		if normalizedID == "" {
			normalizedID = strings.TrimSpace(id)
		}
		rawURL, ok := source[id].(string)
		if !ok || normalizedID == "" || notionrecordmap.AccessDenied(emoji[normalizedID]) {
			continue
		}
		if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
			out[normalizedID] = trimmed
		}
	}
	return out
}

func pruneDanglingBlocks(blocks map[string]map[string]any) map[string]map[string]any {
	for id, block := range blocks {
		if notionrecordmap.StringValue(block["type"]) == "" && !notionrecordmap.AccessDenied(block) || notionrecordmap.StringValue(block["id"]) == "" {
			delete(blocks, id)
		}
	}
	return blocks
}

// GetTitle returns the plain-text title of a block, reading its "title"
// property. It returns "" for a nil block or a block without a title.
//
// Deprecated: Use Snapshot.Page.Title for the resolved page title.
func GetTitle(block map[string]any) string {
	if block == nil {
		return ""
	}
	properties := notionrecordmap.AsMap(block["properties"])
	return PlainText(properties["title"])
}

// PlainText flattens a Notion rich-text property into its concatenated plain
// text, taking the leading text segment of each part, and returns the trimmed
// result. It returns "" when the property has no text parts.
//
// Deprecated: Use Snapshot.Page.Title for the resolved page title.
func PlainText(property any) string {
	return plainText(property, nil)
}

func plainText(value any, recordMap *NormalizedRecordMap) string {
	parts := notionrecordmap.AsSlice(value)
	var b strings.Builder
	for _, partValue := range parts {
		part := notionrecordmap.AsSlice(partValue)
		if len(part) == 0 {
			if text, ok := partValue.(string); ok {
				b.WriteString(text)
			}
			continue
		}
		text, ok := part[0].(string)
		if !ok || notionrecordmap.Suggested(part) {
			continue
		}
		if recordMap != nil && text == mentionCharacter {
			if mention, found := mentionText(*recordMap, part); found {
				text = mention
			}
		}
		if len(parts) == 1 {
			return strings.TrimSpace(text)
		}
		b.WriteString(text)
	}
	return strings.TrimSpace(b.String())
}

// mentionCharacter stands for a mention in rich text. What it refers to is kept
// in the decorations of the part: ["‣", [["d", {"start_date": "2026-12-24"}]]].
const mentionCharacter = "‣"

// pageTitle returns the plain-text title of the page with the given root block.
// Unlike GetTitle it writes out mentions, so a title reads "Meeting 2026-12-24"
// and not "Meeting ‣".
func pageTitle(recordMap NormalizedRecordMap, block map[string]any) string {
	return plainText(pageTitleValue(recordMap, block), &recordMap)
}

// pageTitleValue returns the rich-text title of a page. A database is named by
// its collection; a title on its block is a leftover.
func pageTitleValue(recordMap NormalizedRecordMap, block map[string]any) any {
	switch notionrecordmap.StringValue(block["type"]) {
	case "collection_view", "collection_view_page":
		name := recordMap.Collection[blockCollectionID(recordMap, block)]["name"]
		if PlainText(name) != "" {
			return name
		}
	}
	return notionrecordmap.AsMap(block["properties"])["title"]
}

// mentionText reports whether a rich-text part is a mention and returns its
// text, which is empty when the mention has none that fits a title or refers to
// a record that is not in the record map.
func mentionText(recordMap NormalizedRecordMap, part []any) (string, bool) {
	if len(part) < 2 || notionrecordmap.StringValue(part[0]) != mentionCharacter {
		return "", false
	}
	mention := false
	for _, value := range notionrecordmap.AsSlice(part[1]) {
		decoration := notionrecordmap.AsSlice(value)
		if len(decoration) < 2 {
			continue
		}
		mention = true
		text := ""
		switch target := decoration[1]; notionrecordmap.StringValue(decoration[0]) {
		case "d":
			text = dateMentionText(notionrecordmap.AsMap(target))
		case "u":
			text = notionrecordmap.StringValue(recordMap.NotionUser[notionid.NormalizeBlockID(target)]["name"])
		case "p":
			// Mentions in the title of the mentioned page are left out, because
			// they can lead back here.
			title := PlainText(pageTitleValue(recordMap, recordMap.Block[notionid.NormalizeBlockID(target)]))
			text = strings.TrimSpace(strings.ReplaceAll(title, mentionCharacter, ""))
		case "lm":
			text = notionrecordmap.StringValue(notionrecordmap.AsMap(target)["title"])
		}
		if text != "" {
			return text, true
		}
	}
	return "", mention
}

// dateMentionText writes a date in ISO form, which reads the same in every
// language: "2026-12-24 09:00 → 10:00".
func dateMentionText(date map[string]any) string {
	start, end := notionrecordmap.StringValue(date["start_date"]), notionrecordmap.StringValue(date["end_date"])
	if start == "" {
		return ""
	}
	if end == start {
		end = ""
	}
	text := strings.TrimSpace(start + " " + notionrecordmap.StringValue(date["start_time"]))
	if until := strings.TrimSpace(end + " " + notionrecordmap.StringValue(date["end_time"])); until != "" {
		text += " → " + until
	}
	return text
}

// PageContentIDs returns the normalized IDs of the blocks reachable from the
// given page, in depth-first content order starting at the page itself.
// Duplicate and missing blocks are skipped. It returns an empty slice when the
// page is not present in the record map.
func PageContentIDs(recordMap NormalizedRecordMap, pageID string) []string {
	blocks := recordMap.Block
	rootID := notionid.NormalizeBlockID(pageID)
	seen := map[string]struct{}{}
	out := []string{}
	var walk func(any, int)
	walk = func(value any, depth int) {
		id := notionid.NormalizeBlockID(value)
		if id == "" || depth > notionrecordmap.MaxContentDepth {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		block := blocks[id]
		if block == nil {
			return
		}
		out = append(out, id)
		for _, child := range notionrecordmap.AsSlice(block["content"]) {
			walk(child, depth+1)
		}
	}
	if blocks[rootID] != nil {
		walk(rootID, 0)
	}
	return out
}

// SubpageLink identifies a child page found within a page's record map by its
// normalized page ID and plain-text title.
type SubpageLink struct {
	PageID string `json:"page_id"`
	Title  string `json:"title"`
}

// SubpageLinks returns pages and full-page databases in the record map other than the given
// root page, as SubpageLinks sorted by block key. It is used to surface links
// to nested pages.
func SubpageLinks(recordMap NormalizedRecordMap, pageID string) []SubpageLink {
	rootCompact := notionid.CompactID(pageID)
	keys := make([]string, 0, len(recordMap.Block))
	for key := range recordMap.Block {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := []SubpageLink{}
	for _, key := range keys {
		block := recordMap.Block[key]
		kind := notionrecordmap.StringValue(block["type"])
		if kind != "page" && kind != "collection_view_page" {
			continue
		}
		if notionid.CompactID(block["id"]) == rootCompact {
			continue
		}
		out = append(out, SubpageLink{PageID: notionid.NormalizeBlockID(block["id"]), Title: PlainText(pageTitleValue(recordMap, block))})
	}
	return out
}

func firstValue(values ...any) any {
	for _, value := range values {
		if notionrecordmap.StringValue(value) != "" {
			return value
		}
	}
	return ""
}

func defaultMap(value any) any {
	if value == nil {
		return map[string]any{}
	}
	return value
}
