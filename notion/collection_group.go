package notion

import (
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// noGroupValue is the label of the group of rows without a value.
const noGroupValue = "No value"

type collectionGroup struct {
	Key       string
	Label     string // names the group in the view and in result keys; readers see collectionGroupHeading
	ValueType string // group value type from the spec (select, status, ...); used to construct result keys
	Value     any    // group value from the spec
	RowIDs    []string
	Hidden    bool
	Collapsed bool
}

// withoutValue reports whether the group collects the rows that have no value.
// An option may have the same name as that group.
func (group collectionGroup) withoutValue() bool {
	label, _ := collectionGroupValueLabel(group.Value)
	return label == "" && group.Label == noGroupValue
}

func renderCollectionGroups(out *strings.Builder, rm recordMap, groups []collectionGroup, input RenderInput, renderRows func([]string)) {
	out.WriteString(`<div class="notion-collection-groups">`)
	for _, group := range groups {
		if group.Hidden || len(group.RowIDs) == 0 {
			continue
		}
		if !rm.withinOutput() {
			break
		}
		tag := "section"
		if group.Collapsed {
			tag = "details"
		}
		out.WriteString(`<`)
		out.WriteString(tag)
		out.WriteString(` class="notion-collection-group`)
		if group.Collapsed {
			out.WriteString(` notion-collection-group--collapsed`)
		}
		out.WriteString(`">`)
		if group.Collapsed {
			out.WriteString(`<summary>`)
			renderCollectionGroupHeading(out, rm, group, input)
			out.WriteString(`</summary>`)
		} else {
			out.WriteString(`<h3>`)
			renderCollectionGroupHeading(out, rm, group, input)
			out.WriteString(`</h3>`)
		}
		renderRows(group.RowIDs)
		out.WriteString(`</`)
		out.WriteString(tag)
		out.WriteString(`>`)
	}
	out.WriteString(`</div>`)
}

func renderCollectionGroupHeading(out *strings.Builder, rm recordMap, group collectionGroup, input RenderInput) {
	out.WriteString(`<span class="notion-collection-group__label">`)
	out.WriteString(html.EscapeString(collectionGroupHeading(rm, group, input)))
	out.WriteString(`</span><span class="notion-collection-group__count">`)
	out.WriteString(strconv.Itoa(len(group.RowIDs)))
	out.WriteString(`</span>`)
}

// collectionGroupHeading returns the name readers see for a group: a person's
// name instead of their ID, and dates and fixed labels in the page's language.
func collectionGroupHeading(rm recordMap, group collectionGroup, input RenderInput) string {
	if group.withoutValue() {
		return input.t("notion.no_value", noGroupValue)
	}
	switch group.ValueType {
	case "person", "created_by", "last_edited_by":
		if IsNormalizedID(NormalizeID(group.Label)) {
			return firstNonBlank(rm.userName(group.Label), input.t("notion.person", "Person"))
		}
	case "date", "created_time", "last_edited_time":
		return collectionDateGroupHeading(group, rm.dateLayouts(input))
	case "checkbox":
		return yesNo(formulaBool(group.Label), input)
	}
	return group.Label
}

func collectionDateGroupHeading(group collectionGroup, layouts dateLayouts) string {
	value, _ := group.Value.(map[string]any)
	if stringValue(value["type"]) != "day" {
		if label, _, _ := formatDateRangeMention(value["range"], layouts); label != "" {
			return label
		}
	}
	label, _ := collectionDateTextLabel(group.Label, layouts)
	return firstNonBlank(label, group.Label)
}

func collectionGroups(query collectionQuery, fallbackRowIDs []string, specs []collectionGroup, input RenderInput) []collectionGroup {
	if len(query.Results) == 0 {
		return nil
	}
	keys := make([]string, 0, len(query.Results))
	for key := range query.Results {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// Index non-empty buckets by key and by decoded label so the configured
	// group order (view.Format["collection_groups"], carried in specs) can drive
	// the emitted sequence. Notion shows groups in the user-arranged order, not
	// alphabetically by query-result key.
	idsByKey := make(map[string][]string, len(keys))
	keyByLabel := make(map[string]string, len(keys))
	keyByNormalizedLabel := make(map[string]string, len(keys))
	for _, key := range keys {
		ids := normalizeRowIDs(query.Results[key].BlockIDs)
		if len(ids) == 0 {
			continue
		}
		idsByKey[key] = ids
		if label := collectionGroupLabel(key); label != "" {
			if _, ok := keyByLabel[label]; !ok {
				keyByLabel[label] = key
			}
			if normalized := normalizeGroupLabel(label); normalized != "" {
				if _, ok := keyByNormalizedLabel[normalized]; !ok {
					keyByNormalizedLabel[normalized] = key
				}
			}
		}
	}

	groups := make([]collectionGroup, 0, len(keys)+1)
	rendered := map[string]struct{}{}
	usedKey := map[string]struct{}{}
	specByLabel := collectionGroupSpecsByLabel(specs)

	emit := func(key string, spec collectionGroup) {
		ids := idsByKey[key]
		if len(ids) == 0 {
			return
		}
		usedKey[key] = struct{}{}
		for _, id := range ids {
			rendered[id] = struct{}{}
		}
		valueType, _ := splitGroupResultKey(key)
		groups = append(groups, collectionGroup{
			Key:       key,
			Label:     firstNonBlank(spec.Label, collectionGroupLabel(key)),
			ValueType: firstNonBlank(spec.ValueType, valueType),
			Value:     spec.Value,
			RowIDs:    ids,
			Hidden:    spec.Hidden,
			Collapsed: spec.Collapsed,
		})
	}

	// 1) Configured specs, in their declared order. Buckets are assigned to
	//    specs in three global passes by match strength — exact decoded label,
	//    then constructed result key, then normalized label — so a weaker
	//    match by an earlier spec can never steal a bucket from a later spec's
	//    stronger match. Emission still follows spec declaration order.
	matchedKey := make([]string, len(specs))
	claimed := map[string]struct{}{}
	claim := func(index int, key string, ok bool) {
		if !ok || matchedKey[index] != "" {
			return
		}
		if _, taken := claimed[key]; taken {
			return
		}
		claimed[key] = struct{}{}
		matchedKey[index] = key
	}
	for i, spec := range specs {
		if spec.Label == "" {
			continue
		}
		key, ok := keyByLabel[spec.Label]
		claim(i, key, ok)
	}
	for i, spec := range specs {
		if matchedKey[i] != "" || spec.Label == "" {
			continue
		}
		key, ok := specResultKey(spec, idsByKey)
		claim(i, key, ok)
	}
	for i, spec := range specs {
		if matchedKey[i] != "" || spec.Label == "" {
			continue
		}
		key, ok := keyByNormalizedLabel[normalizeGroupLabel(spec.Label)]
		claim(i, key, ok)
	}
	for i, spec := range specs {
		key := matchedKey[i]
		if key == "" {
			continue
		}
		if _, done := usedKey[key]; done {
			continue
		}
		emit(key, spec)
	}
	// 2) Any remaining buckets, deterministically by sorted key.
	for _, key := range keys {
		if _, done := usedKey[key]; done {
			continue
		}
		label := collectionGroupLabel(key)
		spec, ok := specByLabel[label]
		if !ok {
			spec = specByLabel[normalizeGroupLabel(label)]
		}
		emit(key, spec)
	}
	// 3) Rows not covered by any bucket.
	extra := make([]string, 0)
	for _, id := range normalizeRowIDs(fallbackRowIDs) {
		if _, ok := rendered[id]; !ok {
			extra = append(extra, id)
		}
	}
	if len(extra) > 0 {
		groups = append(groups, collectionGroup{Key: "other", Label: input.t("notion.other", "Other"), RowIDs: extra})
	}
	return groups
}

func collectionGroupSpecsByLabel(specs []collectionGroup) map[string]collectionGroup {
	out := make(map[string]collectionGroup, len(specs)*2)
	for _, spec := range specs {
		if spec.Label == "" {
			continue
		}
		out[spec.Label] = spec
		if normalized := normalizeGroupLabel(spec.Label); normalized != spec.Label {
			if _, ok := out[normalized]; !ok {
				out[normalized] = spec
			}
		}
	}
	return out
}

// specResultKey matches a spec to a query-result bucket by constructing the
// server-side key ("results:<type>:<label>", optionally query-escaped). This
// covers labels whose keys do not decode cleanly back to the label text.
func specResultKey(spec collectionGroup, idsByKey map[string][]string) (string, bool) {
	if spec.ValueType == "" || spec.Label == "" {
		return "", false
	}
	candidates := []string{
		"results:" + spec.ValueType + ":" + spec.Label,
	}
	if escaped := url.QueryEscape(spec.Label); escaped != spec.Label {
		candidates = append(candidates, "results:"+spec.ValueType+":"+escaped)
	}
	for _, candidate := range candidates {
		if _, ok := idsByKey[candidate]; ok {
			return candidate, true
		}
	}
	return "", false
}

func normalizeGroupLabel(label string) string {
	return strings.ToLower(strings.TrimSpace(label))
}

// collectionGroupsFromView groups the rows by their own property values when
// the query returned no groups. Values that only refer to a record or that
// Notion computes do not name a group, so those rows stay ungrouped.
func collectionGroupsFromView(rm recordMap, coll collection, property string, specs []collectionGroup, rowIDs []string) []collectionGroup {
	if property == "" {
		return nil
	}
	schema := coll.Schema[property]
	switch schema.Type {
	case "", "title", "text", "select", "multi_select", "status", "checkbox", "url", "email", "phone_number":
	default:
		return nil
	}
	groupRows := map[string][]string{}
	for _, id := range normalizeRowIDs(rowIDs) {
		row, ok := rm.Block[NormalizeID(id)]
		if !ok {
			continue
		}
		labels := collectionGroupRowLabels(row.Properties[property], schema)
		if len(labels) == 0 {
			labels = []string{noGroupValue}
		}
		trimmed := make([]string, 0, len(labels))
		for _, label := range labels {
			label = strings.TrimSpace(label)
			if label == "" {
				label = noGroupValue
			}
			trimmed = append(trimmed, label)
		}
		// Rows are already unique, so deduping a row's labels keeps each
		// group's row list unique without searching it.
		labels = notionrecordmap.DedupeStrings(trimmed)
		// A row with several labels is shown once in each of their groups, and
		// the page paid for it once.
		if !rm.spendRows(len(labels) - 1) {
			break
		}
		for _, label := range labels {
			groupRows[label] = append(groupRows[label], id)
		}
	}
	if len(groupRows) == 0 {
		return nil
	}
	groups := make([]collectionGroup, 0, len(groupRows))
	used := map[string]struct{}{}
	for _, spec := range specs {
		ids := groupRows[spec.Label]
		if _, repeated := used[spec.Label]; repeated || len(ids) == 0 {
			continue
		}
		used[spec.Label] = struct{}{}
		groups = append(groups, collectionGroup{Key: spec.Key, Label: spec.Label, ValueType: schema.Type, RowIDs: ids, Hidden: spec.Hidden, Collapsed: spec.Collapsed})
	}
	extraLabels := make([]string, 0, len(groupRows))
	for label := range groupRows {
		if _, ok := used[label]; !ok {
			extraLabels = append(extraLabels, label)
		}
	}
	sort.Strings(extraLabels)
	for _, label := range extraLabels {
		groups = append(groups, collectionGroup{Key: "derived:" + label, Label: label, ValueType: schema.Type, RowIDs: groupRows[label]})
	}
	if len(groups) == 0 {
		return nil
	}
	return groups
}

func collectionGroupProperty(view collectionView) string {
	for _, value := range []any{
		view.Query2["group_by"],
		view.Query["group_by"],
		view.Format["collection_group_by"],
		view.Format["board_columns_by"],
		view.Format["group_by"],
	} {
		if property := collectionFormatPropertyID(value); property != "" {
			return property
		}
	}
	for _, spec := range collectionGroupSpecs(view.Format["collection_groups"], "") {
		if spec.Key != "" {
			return spec.Key
		}
	}
	return ""
}

func collectionGroupSpecs(value any, fallbackProperty string) []collectionGroup {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	groups := make([]collectionGroup, 0, len(items))
	for _, item := range items {
		data, ok := item.(map[string]any)
		if !ok {
			continue
		}
		property := firstNonBlank(stringValue(data["property"]), fallbackProperty)
		if fallbackProperty != "" && property != "" && property != fallbackProperty {
			continue
		}
		groupValue := data["value"]
		valueObject, isObject := groupValue.(map[string]any)
		if isObject {
			groupValue = valueObject["value"]
		}
		label, ok := collectionGroupValueLabel(groupValue)
		if !ok {
			continue
		}
		groups = append(groups, collectionGroup{
			Key:       property,
			Label:     firstNonBlank(label, noGroupValue),
			ValueType: stringValue(valueObject["type"]),
			Value:     groupValue,
			Hidden:    collectionGroupHidden(data),
			Collapsed: collectionGroupCollapsed(data),
		})
	}
	return groups
}

func collectionGroupHidden(data map[string]any) bool {
	if boolValue(data["hidden"]) {
		return true
	}
	visible, ok := data["visible"].(bool)
	return ok && !visible
}

func collectionGroupCollapsed(data map[string]any) bool {
	for _, key := range []string{"is_collapsed", "isCollapsed", "collapsed", "is_collapsed_by_default"} {
		if boolValue(data[key]) {
			return true
		}
	}
	return false
}

// collectionGroupValueLabel returns the text that names a group value in result
// keys: the option or status group, the person's ID, or the first day of a date
// range. It is "" for the rows without a value, and false for a value that has
// no such name.
func collectionGroupValueLabel(value any) (string, bool) {
	data, ok := value.(map[string]any)
	if !ok {
		if number, ok := value.(float64); ok {
			return formatFloat(number), true
		}
		return plainText(value), true
	}
	if dates, ok := data["range"].(map[string]any); ok {
		label := firstNonBlank(stringValue(dates["start_date"]), stringValue(dates["end_date"]))
		return label, label != ""
	}
	for _, key := range []string{"option", "group", "id", "value"} {
		if data[key] != nil {
			return collectionGroupValueLabel(data[key])
		}
	}
	return "", false
}

func collectionGroupRowLabels(value any, schema collectionProperty) []string {
	switch schema.Type {
	case "select", "multi_select", "status":
		return collectionPlainValues(value)
	case "checkbox":
		normalized := strings.ToLower(strings.TrimSpace(plainText(value)))
		if normalized == "yes" || normalized == "true" || normalized == "checked" || normalized == "1" {
			return []string{"true"}
		}
		if normalized == "no" || normalized == "false" || normalized == "unchecked" || normalized == "0" {
			return []string{"false"}
		}
		return nil
	default:
		text := strings.TrimSpace(plainText(value))
		if text == "" {
			return nil
		}
		return []string{text}
	}
}

func normalizeRowIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		normalized := NormalizeID(id)
		if normalized != "" {
			out = append(out, normalized)
		}
	}
	return notionrecordmap.DedupeStrings(out)
}

// splitGroupResultKey splits "results:<type>:<label>". The label may itself
// contain colons.
func splitGroupResultKey(key string) (string, string) {
	rest := strings.TrimPrefix(strings.TrimSpace(key), "results:")
	valueType, label, ok := strings.Cut(rest, ":")
	if !ok {
		return "", rest
	}
	return valueType, label
}

// currentGroupResultKey returns the key a group result has in current
// snapshots. Older ones printed object values as Go maps, such as
// "results:person:map[id:... table:...]", and those queries asked Notion for
// the rows without a value.
func currentGroupResultKey(key string) string {
	key = strings.TrimSpace(key)
	valueType, label := splitGroupResultKey(key)
	switch valueType {
	case "", "select", "multi_select", "text", "url":
		return key
	}
	if strings.HasPrefix(label, "map[") && strings.HasSuffix(label, "]") {
		return "results:" + valueType + ":uncategorized"
	}
	return key
}

func collectionGroupLabel(key string) string {
	if !strings.HasPrefix(strings.TrimSpace(key), "results:") {
		return "Group"
	}
	_, label := splitGroupResultKey(key)
	label = strings.TrimSpace(label)
	if decoded, err := url.QueryUnescape(label); err == nil {
		label = decoded
	}
	if label == "" || strings.EqualFold(label, "uncategorized") {
		return noGroupValue
	}
	return label
}

// reportedGroup returns a group that the query reply lists, or false when its
// value has no name.
func reportedGroup(column collectionBoardColumn) (collectionGroup, bool) {
	label, ok := collectionGroupValueLabel(column.Value["value"])
	return collectionGroup{
		Label:     firstNonBlank(label, noGroupValue),
		ValueType: stringValue(column.Value["type"]),
		Value:     column.Value["value"],
		Hidden:    collectionBoardColumnHidden(column),
	}, ok
}

// unlistedGroupSpecs returns the reported groups that the saved view does not
// list. Notion does not add a new option or month to the view.
func unlistedGroupSpecs(reported []collectionBoardColumn, listed []collectionGroup) []collectionGroup {
	listedByLabel := collectionGroupSpecsByLabel(listed)
	specs := make([]collectionGroup, 0, len(reported))
	for _, column := range reported {
		group, ok := reportedGroup(column)
		if _, isListed := listedByLabel[group.Label]; ok && !isListed {
			specs = append(specs, group)
		}
	}
	return specs
}

// boardColumnGroups returns the board's columns, and which result keys are
// hidden. A column can be hidden in the saved view, in the query reply, or
// both, and the reply need not list it.
func boardColumnGroups(view collectionView, columns []collectionBoardColumn) ([]collectionGroup, map[string]bool) {
	hidden, hiddenLabels := map[string]bool{}, map[string]bool{}
	for _, spec := range collectionGroupSpecs(view.Format["board_columns"], collectionFormatPropertyID(view.Format["board_columns_by"])) {
		key := boardColumnKey(spec)
		hidden[key] = hidden[key] || spec.Hidden
		if spec.Hidden {
			hiddenLabels[spec.Label] = true
		}
	}
	groups := make([]collectionGroup, 0, len(columns))
	for _, column := range columns {
		group, ok := reportedGroup(column)
		if !ok {
			continue
		}
		group.Key = boardColumnKey(group)
		// By label for a column that the view lists under another type, as it
		// does after a select property became a status.
		if _, listed := hidden[group.Key]; group.Hidden || (!listed && hiddenLabels[group.Label]) {
			hidden[group.Key] = true
		}
		groups = append(groups, group)
	}
	return groups, hidden
}

func boardColumnKey(group collectionGroup) string {
	label := group.Label
	if group.withoutValue() {
		label = "uncategorized"
	}
	return "results:" + firstNonBlank(group.ValueType, "select") + ":" + label
}

func boardColumnHeading(rm recordMap, group collectionGroup, input RenderInput) string {
	if group.withoutValue() {
		switch group.ValueType {
		case "", "select", "status":
			return input.t("notion.no_status", "No status")
		}
	}
	return collectionGroupHeading(rm, group, input)
}
