package notionrecordmap

// CollectionGrouping describes how a collection view splits its rows into
// groups: the columns of a board, or the sections of a grouped table, list, or
// gallery.
type CollectionGrouping struct {
	By        any               // the view's group-by setting, as Notion stores it
	ResultKey string            // query result key under which Notion reports the groups
	Groups    []CollectionGroup // the groups the view lists, in the author's order
}

// CollectionGroup is one group of a collection view.
type CollectionGroup struct {
	Property any            // ID of the property the rows are grouped by
	Value    map[string]any // group value as Notion stores it, such as {"type": "select", "value": "Ready"}
	Label    string         // option or group name, person ID, or start date; "uncategorized" without a value
	Key      string         // "<type>:<label>", which follows "results:" in the query result
	Filter   map[string]any // selects the rows of the group; nil when no filter is known for its type
	Hidden   bool           // the author hid the group in this view
}

// ViewGrouping returns the grouping by which the rows of a collection view are
// queried, or nil when they are queried as one ungrouped list. That includes
// views grouped by a type without a known filter, whose rows would otherwise be
// missing. A view that hides a group always keeps its grouping, because one
// list would return the hidden rows as well.
func ViewGrouping(view map[string]any) *CollectionGrouping {
	format := AsMap(view["format"])
	viewType := StringValue(view["type"])
	grouping := &CollectionGrouping{By: format["collection_group_by"], ResultKey: viewType + "_groups"}
	listed := AsSlice(format["collection_groups"])
	if viewType == "board" {
		grouping.By, grouping.ResultKey = format["board_columns_by"], "board_columns"
		if columns := AsSlice(format["board_columns"]); len(columns) > 0 {
			listed = columns
		}
	}
	if grouping.By == nil {
		return nil
	}
	hidden, unknown := false, false
	for _, entry := range listed {
		group := ParseCollectionGroup(entry)
		hidden = hidden || group.Hidden
		unknown = unknown || group.Filter == nil
		grouping.Groups = append(grouping.Groups, group)
	}
	if unknown && !hidden {
		return nil
	}
	return grouping
}

// ParseCollectionGroup reads one group as a view lists it or as Notion reports
// it in a query result.
func ParseCollectionGroup(entry any) CollectionGroup {
	record := AsMap(entry)
	value := AsMap(record["value"])
	valueType := StringValue(value["type"])
	label, filter := groupLabelAndFilter(valueType, value["value"])
	hidden, _ := record["hidden"].(bool)
	visible, explicit := record["visible"].(bool)
	return CollectionGroup{
		Property: record["property"],
		Value:    value,
		Label:    label,
		Key:      valueType + ":" + label,
		Filter:   filter,
		Hidden:   hidden || (explicit && !visible),
	}
}

// groupLabelAndFilter returns the label of a group and the filter that selects
// its rows. It knows only filters that Notion accepts: a single rejected filter
// makes the query of the whole view fail.
func groupLabelAndFilter(valueType string, value any) (string, map[string]any) {
	if value == nil {
		return "uncategorized", map[string]any{"operator": "is_empty"}
	}
	fields := AsMap(value)
	switch valueType {
	case "checkbox":
		return scalarLabelAndFilter("checkbox_is", value)
	case "multi_select":
		return scalarLabelAndFilter("enum_contains", value)
	case "select":
		return scalarLabelAndFilter("enum_is", value)
	case "text", "url":
		return scalarLabelAndFilter("string_starts_with", value)
	case "status":
		if fields == nil {
			fields = map[string]any{"option": value}
		}
		if option, _ := fields["option"].(string); option != "" {
			return option, groupFilter("status_is", "is_option", option)
		}
		if group, _ := fields["group"].(string); group != "" {
			return group, groupFilter("status_is", "is_group", group)
		}
	case "person":
		id, _ := fields["id"].(string)
		table, _ := fields["table"].(string)
		if id != "" && table != "" {
			return id, groupFilter("person_contains", "exact", map[string]any{"id": id, "table": table})
		}
	case "date":
		dates := AsMap(fields["range"])
		start, _ := dates["start_date"].(string)
		end, _ := dates["end_date"].(string)
		if start != "" && end != "" {
			return start, groupFilter("date_is_within", "exact", map[string]any{"type": "daterange", "start_date": start, "end_date": end})
		}
	}
	return "", nil
}

// scalarLabelAndFilter handles types whose group value is a plain value, or an
// object that holds one under "value".
func scalarLabelAndFilter(operator string, value any) (string, map[string]any) {
	if fields := AsMap(value); fields != nil {
		value = fields["value"]
	}
	label := LooseStringValue(value)
	if label == "" || AsMap(value) != nil || AsSlice(value) != nil {
		return "", nil
	}
	return label, groupFilter(operator, "exact", value)
}

func groupFilter(operator string, valueType string, value any) map[string]any {
	return map[string]any{"operator": operator, "value": map[string]any{"type": valueType, "value": value}}
}
