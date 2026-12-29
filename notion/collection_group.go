package notion

import (
	"html"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// noGroupValue is the label of the group of rows without a value.
const noGroupValue = "No value"

type collectionGroup struct {
	PropertyName string
	Key          string
	Label        string // names the group in the view and in result keys; readers see collectionGroupHeading
	ValueType    string // group value type from the spec (select, status, ...); used to construct result keys
	Value        any    // group value from the spec
	RowIDs       []string
	Hidden       bool
	Collapsed    bool
}

// withoutValue reports whether the group collects the rows that have no value.
// An option may have the same name as that group.
func (group collectionGroup) withoutValue() bool {
	return group.Label == noGroupValue && notionrecordmap.GroupValueLabel(group.Value) == ""
}

func renderCollectionGroups(out *strings.Builder, rm recordMap, groups []collectionGroup, input RenderInput, renderRows func([]string)) {
	out.WriteString(`<div class="notion-collection-groups">`)
	for _, group := range groups {
		if group.Hidden {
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
		return emptyGroupHeading(rm, group.PropertyName, input, "notion.no_value", noGroupValue)
	}
	switch group.ValueType {
	case "relation":
		page := rm.Block[NormalizeID(group.Label)]
		if isPageBlock(page.Type) && rm.charge(page.bytes) {
			if title := plainText(pageTitleValue(rm, page)); title != "" {
				return title
			}
		}
		return "1 " + input.t("notion.linked_page", "linked page")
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

func missingGroupRows(query collectionQuery, listed, reported []any) bool {
	if query.CollectionGroupResults.BlockIDs != nil || len(reported) == 0 && len(query.Results) == 0 {
		return false
	}
	hidden := notionrecordmap.HiddenGroups(listed, reported)
	if reported == nil {
		reported = listed
	}
	for _, raw := range reported {
		key := "results:" + notionrecordmap.ParseCollectionGroup(raw).Key
		if !hidden[key] && query.Results[key].BlockIDs == nil {
			return true
		}
	}
	return false
}

func collectionGroups(query collectionQuery, specs []collectionGroup, input RenderInput) []collectionGroup {
	groups := make([]collectionGroup, 0, len(query.Results))
	shown := map[string]bool{}
	for _, spec := range specs {
		rows, ok := query.Results[spec.Key]
		if !ok || shown[spec.Key] {
			continue
		}
		shown[spec.Key] = true
		spec.RowIDs = normalizeRowIDs(rows.BlockIDs)
		groups = append(groups, spec)
	}
	var extra []string
	for key := range query.Results {
		if !shown[key] && len(query.Results[key].BlockIDs) != 0 {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for _, key := range extra {
		kind, _ := splitGroupResultKey(key)
		groups = append(groups, collectionGroup{Key: key, ValueType: kind, Label: collectionGroupLabel(key), RowIDs: normalizeRowIDs(query.Results[key].BlockIDs)})
	}
	if flat := query.CollectionGroupResults.BlockIDs; len(flat) != 0 {
		covered := map[string]bool{}
		for _, group := range groups {
			for _, id := range group.RowIDs {
				covered[id] = true
			}
		}
		other := slices.DeleteFunc(normalizeRowIDs(flat), func(id string) bool { return covered[id] })
		if len(other) != 0 {
			groups = append(groups, collectionGroup{Key: "other", Label: input.t("notion.other", "Other"), RowIDs: other})
		}
	}
	return groups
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
		if !rm.charge(row.bytes) {
			break
		}
		labels := notionrecordmap.DedupeStrings(collectionGroupRowLabels(row.Properties[property], schema))
		if len(labels) == 0 {
			labels = []string{""}
		}
		// A row with several labels is shown once in each of their groups, and
		// the page paid for it once.
		if !rm.spendRows(len(labels) - 1) {
			break
		}
		for _, label := range labels {
			groupRows[label] = append(groupRows[label], id)
		}
	}
	groups := make([]collectionGroup, 0, len(groupRows))
	used := map[string]struct{}{}
	for _, spec := range specs {
		label := spec.Label
		if spec.withoutValue() {
			label = ""
		}
		if _, repeated := used[label]; repeated {
			continue
		}
		used[label] = struct{}{}
		spec.RowIDs, spec.ValueType = groupRows[label], schema.Type
		groups = append(groups, spec)
	}
	extraLabels := make([]string, 0, len(groupRows))
	for label := range groupRows {
		if _, ok := used[label]; !ok {
			extraLabels = append(extraLabels, label)
		}
	}
	slices.SortFunc(extraLabels, func(a, b string) int {
		if a == "" || b == "" {
			if order := strings.Compare(firstNonBlank(a, noGroupValue), firstNonBlank(b, noGroupValue)); order != 0 {
				return order
			}
		}
		return strings.Compare(a, b)
	})
	for _, label := range extraLabels {
		groups = append(groups, collectionGroup{Key: "derived:" + label, Label: firstNonBlank(label, noGroupValue), Value: label, ValueType: schema.Type, RowIDs: groupRows[label]})
	}
	switch schema.Type {
	case "title", "text", "url", "email", "phone_number":
		for i, group := range groups {
			if len(group.RowIDs) != 0 {
				value := rm.Block[group.RowIDs[0]].Properties[property]
				groups[i].Label = firstNonBlank(plainText(value), noGroupValue)
			}
		}
	}
	if len(groups) == 0 {
		return nil
	}
	return groups
}

func collectionGroupRowLabels(value any, schema collectionProperty) []string {
	switch schema.Type {
	case "select", "multi_select", "status":
		return collectionPlainValuesFromText(rawPropertyText(value))
	case "checkbox":
		normalized := strings.ToLower(rawPropertyText(value))
		if normalized == "yes" || normalized == "true" || normalized == "checked" || normalized == "1" {
			return []string{"true"}
		}
		if normalized == "no" || normalized == "false" || normalized == "unchecked" || normalized == "0" {
			return []string{"false"}
		}
		return nil
	default:
		text := rawPropertyText(value)
		if text == "" {
			return nil
		}
		return []string{text}
	}
}

func collectionGroupProperty(view collectionView) string {
	return notionrecordmap.GroupProperty(view.Type, view.Format, view.Query, view.Query2)
}

func collectionGroupSpecs(listed, reported []any, property string, board bool) []collectionGroup {
	specs := make([]collectionGroup, 0, len(listed)+len(reported))
	if board && len(reported) > 0 {
		listed = nil
	}
	positions := make(map[string]int, len(reported))
	for _, entries := range [][]any{reported, listed} {
		for _, raw := range entries {
			data := notionrecordmap.AsMap(raw)
			if field := stringValue(data["property"]); field != "" && property != "" && field != property {
				continue
			}
			group := notionrecordmap.ParseCollectionGroup(raw)
			if i, ok := positions[group.Key]; ok {
				specs[i].Hidden = specs[i].Hidden || group.Hidden
				specs[i].Collapsed = specs[i].Collapsed || collectionGroupCollapsed(data)
				continue
			}
			if len(reported) > 0 {
				positions[group.Key] = len(specs)
			}
			label := group.Label
			if label == "uncategorized" || label == "" {
				label = noGroupValue
			}
			specs = append(specs, collectionGroup{
				Key: "results:" + group.Key, Label: label,
				ValueType: stringValue(group.Value["type"]), Value: group.Value["value"],
				Hidden: group.Hidden, Collapsed: collectionGroupCollapsed(data),
			})
		}
	}
	return specs
}

func collectionGroupCollapsed(data map[string]any) bool {
	for _, key := range []string{"is_collapsed", "isCollapsed", "collapsed", "is_collapsed_by_default"} {
		if boolValue(data[key]) {
			return true
		}
	}
	return false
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
	rest := strings.TrimPrefix(key, "results:")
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
	if label == "" || label == "uncategorized" {
		return noGroupValue
	}
	return label
}

func emptyGroupHeading(rm recordMap, property string, input RenderInput, key, fallback string) string {
	if property == "" {
		return input.t(key, fallback)
	}
	if !rm.charge(len(property)) {
		return ""
	}
	// Hosts with an older catalog already have a localized generic label.
	label := input.t(key, fallback)
	if label == fallback {
		label = "No {property}"
	}
	return strings.Replace(input.t("notion.no_property", label), "{property}", property, 1)
}

func boardColumnHeading(rm recordMap, group collectionGroup, input RenderInput) string {
	if group.withoutValue() {
		switch group.ValueType {
		case "", "select", "status":
			return emptyGroupHeading(rm, group.PropertyName, input, "notion.no_status", "No status")
		}
	}
	return collectionGroupHeading(rm, group, input)
}
