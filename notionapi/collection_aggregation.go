package notionapi

import "github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"

func addCalculationReducers(reducers, view map[string]any, grouping *notionrecordmap.CollectionGrouping) {
	if grouping != nil {
		for _, group := range grouping.Groups {
			// A view-wide total would include rows omitted by the grouped query.
			if group.Hidden {
				return
			}
		}
	}
	calcs := notionrecordmap.ViewCalculations(notionrecordmap.AsMap(view["query2"]), notionrecordmap.AsMap(view["query"]), notionrecordmap.AsMap(view["format"]))
	for _, calc := range calcs {
		if calc.Property == "" {
			continue
		}
		switch calc.Aggregator {
		case "count", "count_values", "unique", "empty", "not_empty", "percent_empty", "percent_not_empty",
			"sum", "average", "median", "min", "max", "range", "earliest_date", "latest_date", "date_range",
			"checked", "unchecked", "percent_checked", "percent_unchecked":
			reducers[calc.Key()] = map[string]any{"type": "aggregation", "aggregation": map[string]any{"property": calc.Property, "aggregator": calc.Aggregator}}
		}
	}
}
