package notionrecordmap

import (
	"maps"
	"strconv"
)

// CollectionGrouping describes how a collection view splits its rows into
// groups: the columns of a board, or the sections of a grouped table, list, or
// gallery.
type CollectionGrouping struct {
	By        map[string]any
	ResultKey string            // query result key under which Notion reports the groups
	Groups    []CollectionGroup // the groups the view lists, in the author's order
}

// CollectionGroup is one group of a collection view.
type CollectionGroup struct {
	Property any            // ID of the property the rows are grouped by
	Value    map[string]any // group value as Notion stores it, such as {"type": "select", "value": "Ready"}
	Label    string         // option or group name, person ID, or start date; "uncategorized" without a value
	Key      string         // "<type>:<label>", which follows "results:" in the query result
	Hidden   bool           // the author hid the group in this view
}

// ListedGroups returns the saved lanes in view order, including legacy boards.
func ListedGroups(kind string, format map[string]any) []any {
	if kind == "board" {
		for _, key := range []string{"board_columns", "board_groups2"} {
			if values := AsSlice(format[key]); len(values) > 0 {
				return values
			}
		}
	}
	return AsSlice(format["collection_groups"])
}

func CollectionSpaceID(records ...map[string]any) string {
	for _, record := range records {
		ptr := AsMap(AsMap(record["format"])["collection_pointer"])
		if id := FirstNonEmpty(IDValue(ptr["spaceId"]), IDValue(ptr["space_id"]), IDValue(record["space_id"]), IDValue(record["spaceId"])); id != "" {
			return id
		}
	}
	return ""
}

type QueryViewKey struct{ CollectionID, ViewID string }

func QueryView(rm map[string]any, cid string, view, block map[string]any) (map[string]any, string) {
	coll := collectionRecord(rm, cid)
	space := CollectionSpaceID(view, coll, block)
	format := AsMap(view["format"])
	kind := StringValue(view["type"])
	by := groupBy(kind, format, AsMap(view["query"]), AsMap(view["query2"]))
	property := IDValue(by["property"])
	typ := StringValue(AsMap(AsMap(coll["schema"])[property])["type"])
	if property == "" || typ == "" || by["type"] == typ {
		return view, space
	}
	key := "collection_group_by"
	if kind == "board" {
		key = "board_columns_by"
	}
	view = maps.Clone(view)
	view["format"] = maps.Clone(format)
	EnsureMap(view, "format")[key] = WithGroupType(by, typ)
	return view, space
}

func WithGroupType(by map[string]any, typ string) map[string]any {
	by = maps.Clone(by)
	by["type"] = typ
	if typ == "status" && by["groupBy"] != "group" {
		by["groupBy"] = "option"
	}
	return by
}

func (g *CollectionGrouping) ResultType(results map[string]any) string {
	for _, raw := range AsSlice(AsMap(results[g.ResultKey])["results"]) {
		if typ, _ := AsMap(AsMap(raw)["value"])["type"].(string); typ != "" {
			return typ
		}
	}
	for _, group := range g.Groups {
		if typ, _ := group.Value["type"].(string); typ != "" && (group.Property == nil || group.Property == g.By["property"]) {
			return typ
		}
	}
	return ""
}

func ViewGrouping(view map[string]any) *CollectionGrouping {
	format := AsMap(view["format"])
	kind := StringValue(view["type"])
	by := groupBy(kind, format, AsMap(view["query"]), AsMap(view["query2"]))
	property := IDValue(by["property"])
	if property == "" {
		return nil
	}
	g := &CollectionGrouping{By: by, ResultKey: kind + "_groups"}
	if kind == "board" {
		g.ResultKey = "board_columns"
	}
	for _, entry := range ListedGroups(kind, format) {
		group := ParseCollectionGroup(entry)
		if typ, _ := group.Value["type"].(string); g.By["type"] == nil && group.Property == property && typ != "" {
			g.By = WithGroupType(g.By, typ)
		}
		g.Groups = append(g.Groups, group)
	}
	return g
}

func LegacyGrouping(view map[string]any) (any, []CollectionGroup) {
	format := AsMap(view["format"])
	by, listed := format["collection_group_by"], AsSlice(format["collection_groups"])
	if view["type"] == "board" {
		by = format["board_columns_by"]
		if columns := AsSlice(format["board_columns"]); len(columns) > 0 {
			listed = columns
		}
	}
	if by == nil {
		return nil, nil
	}
	var groups []CollectionGroup
	hidden, unknown := false, false
	for _, entry := range listed {
		group := ParseCollectionGroup(entry)
		hidden = hidden || group.Hidden
		unknown = unknown || group.Filter() == nil
		groups = append(groups, group)
	}
	if unknown && !hidden {
		return nil, nil
	}
	return by, groups
}

func (group CollectionGroup) BucketKey() string {
	value := group.Value["value"]
	fields := AsMap(value)
	switch group.Value["type"] {
	case "status":
		if fields["type"] == "by_group" || fields["type"] == "by_option" {
			return "status:" + StringValue(fields["type"]) + "-" + group.Label
		}
	case "formula":
		if typ := StringValue(fields["type"]); typ != "" {
			return "formula:" + typ + ":" + group.Label
		}
	case "checkbox":
		if value == false {
			return "checkbox:uncategorized"
		}
	}
	return group.Key
}

func HiddenGroups(listed, reported []any) map[string]bool {
	groups := make([]CollectionGroup, 0, len(listed))
	for _, raw := range listed {
		groups = append(groups, ParseCollectionGroup(raw))
	}
	return hiddenGroups(groups, reported)
}

func hiddenGroups(listed []CollectionGroup, reported []any) map[string]bool {
	saved := map[string]bool{}
	hidden := map[string]bool{}
	for _, group := range listed {
		saved[group.BucketKey()] = group.Hidden
		hidden["results:"+group.Key] = group.Hidden
	}
	for _, raw := range reported {
		group := ParseCollectionGroup(raw)
		if group.Value["type"] == "checkbox" {
			key := "results:" + group.Key
			hidden[key] = hidden[key] || group.Hidden
			continue
		}
		hide, listed := saved[group.BucketKey()]
		if !listed && group.Value["type"] == "status" {
			hide = saved["select:"+group.Label]
		}
		hidden["results:"+group.Key] = hide || group.Hidden
	}
	return hidden
}

func (g *CollectionGrouping) Answered(results map[string]any) bool {
	flat := AsSlice(AsMap(results["collection_group_results"])["blockIds"]) != nil || AsSlice(results["blockIds"]) != nil
	if g == nil {
		return flat
	}
	hasRows := func(group CollectionGroup) bool {
		return group.Hidden || AsSlice(AsMap(results["results:"+group.Key])["blockIds"]) != nil
	}
	if reported := AsSlice(AsMap(results[g.ResultKey])["results"]); reported != nil {
		hidden := hiddenGroups(g.Groups, reported)
		for _, raw := range reported {
			group := ParseCollectionGroup(raw)
			if !hidden["results:"+group.Key] && !hasRows(group) {
				return false
			}
		}
		return true
	}
	if flat {
		return true
	}
	for _, group := range g.Groups {
		if !hasRows(group) {
			return false
		}
	}
	return len(g.Groups) != 0 && len(results) != 0
}

// ParseCollectionGroup reads one group as a view lists it or as Notion reports
// it in a query result.
func ParseCollectionGroup(entry any) CollectionGroup {
	record := AsMap(entry)
	value := AsMap(record["value"])
	valueType := StringValue(value["type"])
	label := GroupValueLabel(value["value"])
	payload := value["value"]
	// A formula group's empty bucket can retain its result type.
	if fields := AsMap(payload); valueType == "formula" && len(fields) == 1 && fields["type"] != nil {
		payload = nil
	}
	if payload == nil {
		label = "uncategorized"
	}
	hidden, _ := record["hidden"].(bool)
	visible, explicit := record["visible"].(bool)
	return CollectionGroup{
		Property: record["property"],
		Value:    value,
		Label:    label,
		Key:      valueType + ":" + label,
		Hidden:   hidden || (explicit && !visible),
	}
}

// GroupValueLabel returns the text that names a group value in result
// keys: the option or status group, the person's ID, or the first day of a date
// range. It is "" for the rows without a value.
func GroupValueLabel(value any) string {
	data, ok := value.(map[string]any)
	if !ok {
		if number, ok := value.(float64); ok {
			return strconv.FormatFloat(number, 'f', -1, 64)
		}
		return UntrimmedText(value)
	}
	if data["type"] == "today" || data["type"] == "yesterday" {
		return StringValue(data["type"])
	}
	if dates, ok := data["range"].(map[string]any); ok {
		return FirstNonEmpty(StringValue(dates["start_date"]), StringValue(dates["end_date"]))
	}
	for _, key := range []string{"option", "group", "id", "value"} {
		if data[key] != nil {
			return GroupValueLabel(data[key])
		}
	}
	return ""
}

// StatusGroups maps each option name to its status group.
func StatusGroups(raw map[string]any) map[string]string {
	groups, _ := raw["groups"].([]any)
	if len(groups) == 0 {
		return nil
	}
	groupForID := map[string]string{}
	for _, item := range groups {
		group, _ := item.(map[string]any)
		ids, _ := group["optionIds"].([]any)
		name := StringValue(group["name"])
		for _, id := range ids {
			groupForID[StringValue(id)] = name
		}
	}
	result := map[string]string{}
	options, _ := raw["options"].([]any)
	for _, item := range options {
		option, _ := item.(map[string]any)
		if group := groupForID[StringValue(option["id"])]; group != "" {
			result[StringValue(option["value"])] = group
		}
	}
	return result
}

func (group CollectionGroup) Filter() map[string]any {
	valueType, value := group.Value["type"], group.Value["value"]
	if value == nil {
		return map[string]any{"operator": "is_empty"}
	}
	fields := AsMap(value)
	switch valueType {
	case "checkbox":
		return scalarFilter("checkbox_is", value)
	case "multi_select":
		return scalarFilter("enum_contains", value)
	case "select":
		return scalarFilter("enum_is", value)
	case "text", "url":
		return scalarFilter("string_starts_with", value)
	case "status":
		if fields == nil {
			fields = map[string]any{"option": value}
		}
		if option, _ := fields["option"].(string); option != "" {
			return groupFilter("status_is", "is_option", option)
		}
		if group, _ := fields["group"].(string); group != "" {
			return groupFilter("status_is", "is_group", group)
		}
	case "person":
		id, _ := fields["id"].(string)
		table, _ := fields["table"].(string)
		if id != "" && table != "" {
			return groupFilter("person_contains", "exact", map[string]any{"id": id, "table": table})
		}
	case "date":
		dates := AsMap(fields["range"])
		start, _ := dates["start_date"].(string)
		end, _ := dates["end_date"].(string)
		if start != "" && end != "" {
			return groupFilter("date_is_within", "exact", map[string]any{"type": "daterange", "start_date": start, "end_date": end})
		}
	}
	return nil
}

// scalarFilter handles types whose group value is a plain value, or an
// object that holds one under "value".
func scalarFilter(operator string, value any) map[string]any {
	if fields := AsMap(value); fields != nil {
		value = fields["value"]
	}
	label := LooseStringValue(value)
	if label == "" || AsMap(value) != nil || AsSlice(value) != nil {
		return nil
	}
	return groupFilter(operator, "exact", value)
}

func groupFilter(operator string, valueType string, value any) map[string]any {
	return map[string]any{"operator": operator, "value": map[string]any{"type": valueType, "value": value}}
}

// CollectionCalculation identifies a configured calculation in a view footer.
type CollectionCalculation struct {
	Property   string
	Aggregator string
}

// Key identifies a reducer independently of its order in the query response.
func (c CollectionCalculation) Key() string {
	return "aggregation:" + c.Aggregator + ":" + c.Property
}

// ViewCalculations returns the view's calculations in display order, preferring
// current query settings to older snapshots. Their positions are significant
// for snapshots that only carry an array of results.
func ViewCalculations(sources ...map[string]any) []CollectionCalculation {
	for _, source := range sources {
		for _, key := range []string{"aggregations", "aggregate"} {
			if items, ok := source[key].([]any); ok {
				var out []CollectionCalculation
				for _, item := range items {
					data := AsMap(item)
					property := StringValue(data["property"])
					if property == "" {
						property = StringValue(data["property_id"])
					}
					op, _ := data["aggregator"].(string)
					if op == "" {
						op = StringValue(data["aggregation_type"])
					}
					if op == "" {
						op = StringValue(data["id"])
					}
					out = append(out, CollectionCalculation{Property: property, Aggregator: op})
				}
				return out
			}
		}
	}
	return nil
}
