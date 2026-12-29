package notion

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

type collectionDateBucket struct {
	Key      string
	Label    string
	RowIDs   []string
	Detailed map[string]bool
}

type collectionTimelineEntry struct {
	RowID    string
	Label    string
	StartKey string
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
		_, first, last := collectionDateRange(collectionDateValue(rm, row, coll, dateProperty, input), layouts)
		key := dateKey(first)
		if key == "" {
			unscheduled = append(unscheduled, id)
			continue
		}
		bucket := byKey[key]
		if bucket == nil {
			label, _ := collectionDateTextLabel(key, layouts)
			bucket = &collectionDateBucket{Key: key, Label: label, Detailed: map[string]bool{}}
			byKey[key] = bucket
		}
		bucket.Detailed[id] = len(first) > 10 || last != ""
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

func collectionTimelineEntries(rm recordMap, coll collection, rowIDs []string, dateProperty, endProperty string, input RenderInput) ([]collectionTimelineEntry, []string) {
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
		value := collectionDateValue(rm, row, coll, dateProperty, input)
		if endProperty != "" {
			end := collectionDateValue(rm, row, coll, endProperty, input)
			_, first, _ := collectionDateRange(value, layouts)
			_, last, _ := collectionDateRange(end, layouts)
			value = map[string]any{"start_date": first, "end_date": last}
		}
		entry, ok := collectionTimelineEntryForRow(id, value, propertyDateLayouts(layouts, coll.Schema[dateProperty], value))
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
func collectionDateValue(rm recordMap, row block, coll collection, property string, input RenderInput) any {
	if !rm.charge(row.bytes) {
		return nil
	}
	value := row.propertyValue(property, coll.Schema[property])
	if !collectionPropertyValueEmpty(value) {
		return value
	}
	var timestamp any
	switch coll.Schema[property].Type {
	case "rollup":
		result, ok := newFormulaContext(row, coll, rm, input).rollup(coll.Schema[property].Rollup)
		if ok {
			return result.dateValue()
		}
		return nil
	case "formula":
		computed, ok := evalCollectionFormulaNode(coll.Schema[property].Formula, newFormulaContext(row, coll, rm, input))
		if date, isDate := computed.(time.Time); ok && isDate {
			return map[string]any{"start_date": date.Format(time.RFC3339)}
		}
		return nil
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
	label, first, last := collectionDateRange(value, layouts)
	startKey := dateKey(first)
	if startKey == "" {
		return collectionTimelineEntry{}, false
	}
	start, ok := parseDateKey(startKey)
	if !ok {
		return collectionTimelineEntry{}, false
	}
	end := start
	if endKey := dateKey(last); endKey != "" && endKey != startKey {
		if parsedEnd, ok := parseDateKey(endKey); ok {
			end = parsedEnd
		}
	}
	if end.Before(start) {
		end = start
	}
	if _, err := time.Parse(time.RFC3339, first); err != nil {
		if _, err := time.Parse("2006-01-02T15:04", first); err != nil {
			first = startKey
		}
	}
	return collectionTimelineEntry{
		RowID:    NormalizeID(rowID),
		Label:    firstNonBlank(label, startKey),
		StartKey: first,
		Start:    start,
		End:      end,
	}, true
}

func collectionHideUnscheduled(view collectionView, viewType string) bool {
	for _, key := range []string{viewType + "_hide_unscheduled", "hide_unscheduled", "hide_no_date"} {
		if boolValue(view.Format[key]) {
			return true
		}
	}
	return false
}

func configuredDateProperty(view collectionView, keys ...string) string {
	for _, source := range []map[string]any{view.Query2, view.Query, view.Format} {
		for _, key := range keys {
			if property := collectionFormatPropertyID(source[key]); property != "" {
				return property
			}
		}
	}
	return ""
}

func collectionDateProperty(view collectionView, coll collection, properties []string, viewType string) string {
	if id := configuredDateProperty(view, viewType+"_by", viewType+"_date", viewType+"_date_property", viewType+"_property", "date_by", "date_property", "property"); id != "" {
		if collectionSchemaIsDate(coll, id) {
			return id
		}
		return ""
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
	case "formula", "rollup":
		return schema.ResultType == "date"
	default:
		return false
	}
}

func collectionDateRange(value any, layouts dateLayouts) (string, string, string) {
	if label, start, end := formatDateRangeMention(datePayload(value), layouts); label != "" {
		return label, start, end
	}
	text := rawPropertyText(value)
	if text == "" {
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	text = strings.TrimSpace(text)
	if text == "" || text == "<nil>" {
		return "", "", ""
	}
	if parts, ok := value.([]any); ok && richTextArray(parts) {
		return plainText(value), text, ""
	}
	return text, text, ""
}

func datePayload(value any) map[string]any {
	return findDatePayload(value, false)
}

func findDatePayload(value any, display bool) map[string]any {
	if fields, ok := value.(map[string]any); ok {
		return fields
	}
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	for _, part := range raw {
		arr, ok := part.([]any)
		if !ok || len(arr) < 2 || display && notionrecordmap.Suggested(arr) {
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
			fields, _ := item[1].(map[string]any)
			return fields
		}
	}
	return nil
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
	layouts = propertyDateLayouts(layouts, collectionProperty{}, value)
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
		startDatetime = machineDateTime(startDatetime, startTime)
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
	return label, startDatetime, machineDateTime(endDatetime, endTime)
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

func machineDateTime(day, clock string) string {
	if len(day) == 10 && clock != "" {
		if date, ok := parseFormulaDate(day, clock); ok {
			return date.Format("2006-01-02T15:04")
		}
	}
	return day
}

func propertyDateLayouts(layouts dateLayouts, schema collectionProperty, value any) dateLayouts {
	fields := datePayload(value)
	date := firstNonBlank(stringValue(fields["date_format"]), schema.DateFormat)
	clock := firstNonBlank(stringValue(fields["time_format"]), schema.TimeFormat)
	switch date {
	case "YYYY/MM/DD":
		layouts.date = "2006/01/02"
	case "YYYY-MM-DD":
		layouts.date = "2006-01-02"
	case "MM/DD/YYYY":
		layouts.date = "01/02/2006"
	case "DD/MM/YYYY":
		layouts.date = "02/01/2006"
	case "L", "LL", "l", "ll":
		layouts.date = dateTokenLayouts[date]
	}
	switch clock {
	case "LT", "h:mm A":
		layouts.clock = "3:04 PM"
	case "HH:mm", "H:mm":
		layouts.clock = "15:04"
	}
	if date != "" && date != "relative" || clock != "" {
		layouts.dateTime = layouts.date + " " + layouts.clock
	}
	return layouts
}
