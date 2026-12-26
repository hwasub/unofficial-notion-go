package notion

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type collectionDateBucket struct {
	Key    string
	Label  string
	RowIDs []string
}

type collectionTimelineEntry struct {
	RowID    string
	Label    string
	StartKey string
	EndKey   string
	Start    time.Time
	End      time.Time
}

func collectionDateBuckets(rm recordMap, coll collection, rowIDs []string, dateProperty string, input RenderInput) ([]collectionDateBucket, []string) {
	if dateProperty == "" {
		return nil, rowIDs
	}
	layouts := rm.dateLayouts(input)
	byKey := map[string]*collectionDateBucket{}
	unscheduled := make([]string, 0)
	for _, rawID := range rowIDs {
		id := NormalizeID(rawID)
		row, ok := rm.Block[id]
		if !ok {
			continue
		}
		label, key := collectionDateLabelAndKey(collectionDateValue(row, coll, dateProperty, input), layouts)
		if key == "" {
			unscheduled = append(unscheduled, id)
			continue
		}
		bucket := byKey[key]
		if bucket == nil {
			bucket = &collectionDateBucket{Key: key, Label: firstNonBlank(label, key)}
			byKey[key] = bucket
		}
		bucket.RowIDs = append(bucket.RowIDs, id)
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]collectionDateBucket, 0, len(keys))
	for _, key := range keys {
		out = append(out, *byKey[key])
	}
	return out, unscheduled
}

func collectionTimelineEntries(rm recordMap, coll collection, rowIDs []string, dateProperty string, input RenderInput) ([]collectionTimelineEntry, []string) {
	if dateProperty == "" {
		return nil, rowIDs
	}
	layouts := rm.dateLayouts(input)
	entries := make([]collectionTimelineEntry, 0, len(rowIDs))
	unscheduled := make([]string, 0)
	for _, rawID := range rowIDs {
		id := NormalizeID(rawID)
		row, ok := rm.Block[id]
		if !ok {
			continue
		}
		entry, ok := collectionTimelineEntryForRow(id, collectionDateValue(row, coll, dateProperty, input), layouts)
		if !ok {
			unscheduled = append(unscheduled, id)
			continue
		}
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].Start.Equal(entries[j].Start) {
			return entries[i].Start.Before(entries[j].Start)
		}
		if !entries[i].End.Equal(entries[j].End) {
			return entries[i].End.Before(entries[j].End)
		}
		return entries[i].RowID < entries[j].RowID
	})
	return entries, unscheduled
}

// collectionDateValue returns the date that places a row in a calendar or
// timeline. The created and edited times are fields of the row's page, not
// properties, and count as the day in the caller's time zone.
func collectionDateValue(row block, coll collection, property string, input RenderInput) any {
	value := row.Properties[property]
	if !collectionPropertyValueEmpty(value) {
		return value
	}
	var timestamp any
	switch coll.Schema[property].Type {
	case "created_time":
		timestamp = row.CreatedTime
	case "last_edited_time":
		timestamp = row.LastEditedTime
	default:
		return value
	}
	if day := dateKey(blockTimestampValue(timestamp, input.Location)); day != "" {
		return map[string]any{"start_date": day}
	}
	return value
}

func collectionTimelineEntryForRow(rowID string, value any, layouts dateLayouts) (collectionTimelineEntry, bool) {
	label, startKey, endKey := collectionDateRangeLabelAndKeys(value, layouts)
	if startKey == "" {
		return collectionTimelineEntry{}, false
	}
	start, ok := parseDateKey(startKey)
	if !ok {
		return collectionTimelineEntry{}, false
	}
	end := start
	if endKey != "" {
		if parsedEnd, ok := parseDateKey(endKey); ok {
			end = parsedEnd
		}
	}
	if end.Before(start) {
		end = start
	}
	return collectionTimelineEntry{
		RowID:    NormalizeID(rowID),
		Label:    firstNonBlank(label, startKey),
		StartKey: startKey,
		EndKey:   firstNonBlank(endKey, startKey),
		Start:    start,
		End:      end,
	}, true
}

// collectionHideUnscheduled reports whether the view explicitly hides rows
// without a date value. Only explicit signals hide content — a
// *_hide_unscheduled format flag or a hidden uncategorized group spec; with no
// signal the renderer keeps showing the "No date" section.
func collectionHideUnscheduled(view collectionView, viewType string) bool {
	for _, key := range []string{viewType + "_hide_unscheduled", "hide_unscheduled", "hide_no_date"} {
		if boolValue(view.Format[key]) {
			return true
		}
	}
	items, ok := view.Format["collection_groups"].([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		data, ok := item.(map[string]any)
		if !ok || !collectionGroupHidden(data) {
			continue
		}
		// A hidden spec with no concrete value is the uncategorized group.
		valueObject, isMap := data["value"].(map[string]any)
		if data["value"] == nil || (isMap && valueObject["value"] == nil) {
			return true
		}
	}
	return false
}

// collectionHiddenDateGroupKeys returns the date keys (YYYY-MM-DD) of group
// specs explicitly marked hidden in the view's collection_groups. Date group
// specs carry their date under value.value.range.
func collectionHiddenDateGroupKeys(view collectionView) map[string]struct{} {
	items, ok := view.Format["collection_groups"].([]any)
	if !ok {
		return nil
	}
	hidden := map[string]struct{}{}
	for _, item := range items {
		data, ok := item.(map[string]any)
		if !ok || !collectionGroupHidden(data) {
			continue
		}
		valueObject, _ := data["value"].(map[string]any)
		inner, _ := valueObject["value"].(map[string]any)
		rng, _ := inner["range"].(map[string]any)
		if key := dateKey(firstNonBlank(stringValue(rng["start_date"]), stringValue(rng["end_date"]))); key != "" {
			hidden[key] = struct{}{}
		}
	}
	if len(hidden) == 0 {
		return nil
	}
	return hidden
}

func collectionDateProperty(view collectionView, coll collection, properties []string, viewType string) string {
	for _, key := range []string{
		viewType + "_by",
		viewType + "_date",
		viewType + "_date_property",
		viewType + "_property",
		"date_by",
		"date_property",
		"property",
	} {
		if property := collectionFormatPropertyID(view.Format[key]); collectionSchemaIsDate(coll, property) {
			return property
		}
	}
	for _, property := range properties {
		if collectionSchemaIsDate(coll, property) {
			return property
		}
	}
	keys := make([]string, 0, len(coll.Schema))
	for property := range coll.Schema {
		keys = append(keys, property)
	}
	sort.Strings(keys)
	for _, property := range keys {
		if collectionSchemaIsDate(coll, property) {
			return property
		}
	}
	return ""
}

func collectionFormatPropertyID(value any) string {
	if value == nil {
		return ""
	}
	if property, ok := value.(string); ok {
		return strings.TrimSpace(property)
	}
	if data, ok := value.(map[string]any); ok {
		return firstNonBlank(stringValue(data["property"]), stringValue(data["property_id"]), stringValue(data["id"]))
	}
	return ""
}

func collectionSchemaIsDate(coll collection, property string) bool {
	if property == "" {
		return false
	}
	schema, ok := coll.Schema[property]
	if !ok {
		return false
	}
	switch schema.Type {
	case "date", "created_time", "last_edited_time":
		return true
	default:
		return false
	}
}

func collectionDateLabelAndKey(value any, layouts dateLayouts) (string, string) {
	if label, start := richTextDateMention(value, layouts); label != "" {
		return label, dateKey(start)
	}
	if label, start, _ := formatDateRangeMention(value, layouts); label != "" {
		return label, dateKey(start)
	}
	text := plainText(value)
	if text == "" {
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	text = strings.TrimSpace(text)
	if text == "" || text == "<nil>" {
		return "", ""
	}
	return text, dateKey(text)
}

func collectionDateRangeLabelAndKeys(value any, layouts dateLayouts) (string, string, string) {
	if label, start, end := richTextDateRangeMention(value, layouts); label != "" {
		return label, dateKey(start), dateKey(firstNonBlank(end, start))
	}
	if label, start, end := formatDateRangeMention(value, layouts); label != "" {
		return label, dateKey(start), dateKey(firstNonBlank(end, start))
	}
	text := plainText(value)
	if text == "" {
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	text = strings.TrimSpace(text)
	if text == "" || text == "<nil>" {
		return "", "", ""
	}
	key := dateKey(text)
	return text, key, key
}

func richTextDateMention(value any, layouts dateLayouts) (string, string) {
	label, start, _ := richTextDateRangeMention(value, layouts)
	return label, start
}

func richTextDateRangeMention(value any, layouts dateLayouts) (string, string, string) {
	raw, ok := value.([]any)
	if !ok {
		return "", "", ""
	}
	for _, part := range raw {
		arr, ok := part.([]any)
		if !ok || len(arr) < 2 {
			continue
		}
		decorations, ok := arr[1].([]any)
		if !ok {
			continue
		}
		for _, deco := range decorations {
			item, ok := deco.([]any)
			if !ok || len(item) < 2 {
				continue
			}
			kind, _ := item[0].(string)
			if kind != "d" {
				continue
			}
			return formatDateRangeMention(item[1], layouts)
		}
	}
	return "", "", ""
}

func formatDateMention(value any, layouts dateLayouts) (string, string) {
	label, start, _ := formatDateRangeMention(value, layouts)
	return label, start
}

func formatDateRangeMention(value any, layouts dateLayouts) (string, string, string) {
	start, end, startTime, endTime, ok := dateRangeFields(value)
	if !ok || start == "" {
		return "", "", ""
	}
	startLabel, startDatetime := collectionDateTextLabel(start, layouts)
	if startLabel == "" {
		return "", "", ""
	}
	endLabel := ""
	endDatetime := ""
	if end != "" {
		endLabel, endDatetime = collectionDateTextLabel(end, layouts)
	}
	label := startLabel
	if startTime != "" {
		label += " " + collectionClockLabel(startTime, layouts)
	}
	if endLabel != "" && endLabel != startLabel {
		usedEndClock := false
		if sameDay, endClock := sameDayEndClockLabel(start, end, layouts); sameDay && endClock != "" {
			label += " → " + endClock
			usedEndClock = true
		} else {
			label += " → " + endLabel
		}
		if endTime != "" && !usedEndClock {
			label += " " + collectionClockLabel(endTime, layouts)
		}
	} else if endTime != "" {
		label += " → " + collectionClockLabel(endTime, layouts)
	}
	return label, startDatetime, endDatetime
}

func dateRangeFields(value any) (string, string, string, string, bool) {
	data, ok := value.(map[string]any)
	if !ok {
		return "", "", "", "", false
	}
	if payload, payloadType, ok := computedValuePayload(data); ok && strings.EqualFold(payloadType, "date") {
		if payloadData, ok := payload.(map[string]any); ok {
			data = payloadData
		}
	}
	start := cleanDateField(firstNonBlank(stringValue(data["start_date"]), stringValue(data["start"])))
	if start == "" {
		return "", "", "", "", false
	}
	end := cleanDateField(firstNonBlank(stringValue(data["end_date"]), stringValue(data["end"])))
	startTime := cleanDateField(firstNonBlank(stringValue(data["start_time"]), stringValue(data["startTime"])))
	endTime := cleanDateField(firstNonBlank(stringValue(data["end_time"]), stringValue(data["endTime"])))
	return start, end, startTime, endTime, true
}

func cleanDateField(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "<nil>" {
		return ""
	}
	return value
}

func dateKey(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 && isISODatePrefix(value[:10]) {
		return value[:10]
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.Format("2006-01-02")
	}
	for _, field := range strings.Fields(value) {
		field = strings.Trim(field, ".,;()[]{}")
		if len(field) >= 10 && isISODatePrefix(field[:10]) {
			return field[:10]
		}
	}
	return ""
}

func parseDateKey(value string) (time.Time, bool) {
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(value))
	return parsed, err == nil
}

func daysBetween(start time.Time, end time.Time) int {
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	end = time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	return int(end.Sub(start).Hours() / 24)
}

func isISODatePrefix(value string) bool {
	if len(value) != 10 {
		return false
	}
	for i, ch := range value {
		switch i {
		case 4, 7:
			if ch != '-' {
				return false
			}
		default:
			if ch < '0' || ch > '9' {
				return false
			}
		}
	}
	return true
}
