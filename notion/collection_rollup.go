package notion

import (
	"math"
	"slices"
	"strings"
	"time"
)

type rollupSpec struct {
	relation, target, targetType string
	operator, group              string
}

func parseRollup(raw map[string]any) rollupSpec {
	spec := rollupSpec{
		relation:   stringValue(raw["relation_property"]),
		target:     stringValue(raw["target_property"]),
		targetType: stringValue(raw["target_property_type"]),
		operator:   "show_original",
	}
	switch agg := raw["aggregation"].(type) {
	case nil:
	case string:
		spec.operator = agg
	case map[string]any:
		spec.operator = stringValue(agg["operator"])
		spec.group = stringValue(agg["groupName"])
	default:
		spec.operator = ""
	}
	return spec
}

// Formulas and rollups share a recursion path and a per-render work budget.
func (ctx formulaEvalContext) computed(property string, schema collectionProperty, end bool) (any, bool) {
	key := formulaCell{ctx.row.ID, property}
	if ctx.active[key] || ctx.depth >= maxFormulaDepth || !ctx.spend(1) {
		return nil, false
	}
	ctx.active[key] = true
	defer delete(ctx.active, key)
	if schema.Type == "formula" {
		return evalCollectionFormulaNode(schema.Formula, ctx)
	}
	ctx.depth++
	result, ok := ctx.rollup(schema.Rollup)
	if !ok {
		return nil, false
	}
	if end && !result.end.IsZero() {
		return result.end, true
	}
	return result.formulaValue()
}

type rollupResult struct {
	dates  []any
	value  any
	end    time.Time
	target collectionProperty
}

func (r rollupResult) formulaValue() (any, bool) {
	if values, ok := r.value.([]any); ok {
		if len(values) == 1 {
			if _, rich := values[0].([]any); !rich {
				return values[0], true
			}
		}
		var items []string
		size := 0
		for _, item := range values {
			text := formulaString(item)
			size += len(text) + 2
			if size > maxFormulaText {
				return nil, false
			}
			items = append(items, text)
		}
		return strings.Join(items, ", "), true
	}
	return r.value, true
}

func rollupDateText(date time.Time) string {
	if date.Hour() == 0 && date.Minute() == 0 && date.Second() == 0 {
		return date.Format(time.DateOnly)
	}
	return date.Format(time.RFC3339)
}

func (r rollupResult) dateValue() any {
	start, ok := r.value.(time.Time)
	if !ok {
		return nil
	}
	value := map[string]any{"start_date": rollupDateText(start)}
	if !r.end.IsZero() {
		value["end_date"] = rollupDateText(r.end)
	}
	return value
}

func (r rollupResult) render(schema collectionProperty, rm recordMap, input RenderInput) string {
	switch value := r.value.(type) {
	case []any:
		if len(r.dates) > 0 {
			return renderCollectionComputedList(r.dates, "date", r.target, rm, input)
		}
		kind := r.target.Type
		if kind == "formula" || kind == "rollup" {
			kind = r.target.ResultType
		}
		for i, item := range value {
			if date, ok := item.(time.Time); ok {
				value[i] = rollupDateText(date)
			}
		}
		return renderCollectionComputedList(value, kind, r.target, rm, input)
	case time.Time:
		return renderPropertyDate(r.dateValue(), rm, input, r.target)
	default:
		if schema.NumberFormat == "" {
			if strings.HasPrefix(schema.Rollup.operator, "percent_") {
				schema.NumberFormat = "percent"
			}
			if collectionAggregatorUsesPropertyNumberFormat(schema.Rollup.operator) {
				schema.NumberFormat = r.target.NumberFormat
			}
		}
		return renderCollectionFormulaResult(value, schema, rm, input)
	}
}

type rollupValues struct {
	dates                        []any
	target                       collectionProperty
	values                       []any
	seen                         map[string]bool
	rows, filled, matched, bytes int
	latest                       time.Time
}

// An incomplete relation cannot give a reliable total. In particular a missing
// row does not mean an unchecked box or a zero amount.
func (ctx formulaEvalContext) rollup(spec rollupSpec) (rollupResult, bool) {
	if spec.relation == "" || spec.target == "" || spec.operator == "" {
		return rollupResult{}, false
	}
	relation := ctx.row.Properties[spec.relation]
	if !ctx.spend(1 + textWork(relation)/32) {
		return rollupResult{}, false
	}
	ids := collectionMentionIDs(relation, "p")
	if len(ids) > maxCollectionCellValues || len(ids) == 0 && !collectionPropertyValueEmpty(relation) {
		return rollupResult{}, false
	}
	data := rollupValues{rows: len(ids), seen: map[string]bool{}}
	parent := ctx.coll.Schema[spec.relation].CollectionID
	if parent != "" {
		data.target = ctx.rm.Collection[parent].Schema[spec.target]
	}
	for _, id := range ids {
		row, ok := ctx.rm.Block[id]
		if !ok || id == "" || row.Type != "page" || !ctx.spend(16) {
			return rollupResult{}, false
		}
		if parent == "" {
			parent = NormalizeID(row.ParentID)
		}
		if row.ParentID != "" && NormalizeID(row.ParentID) != parent {
			return rollupResult{}, false
		}
		next := ctx
		next.row = row
		next.coll = ctx.rm.Collection[parent]
		target := next.coll.Schema[spec.target]
		if target.Type == "" {
			if next.coll.Schema != nil || spec.targetType == "" {
				return rollupResult{}, false
			}
			target.Type = spec.targetType
		}
		data.target = target
		if spec.operator == "count" {
			continue
		}
		if !data.read(next, spec) {
			return rollupResult{}, false
		}
	}
	return data.aggregate(spec.operator)
}

func (v *rollupValues) read(ctx formulaEvalContext, spec rollupSpec) bool {
	raw := ctx.row.Properties[spec.target]
	if !ctx.spend(1 + textWork(raw)/32) {
		return false
	}
	schema := v.target
	var values []any
	switch schema.Type {
	case "formula", "rollup", "created_time", "last_edited_time", "checkbox", "date", "number":
		if (schema.Type == "date" || schema.Type == "number") && collectionPropertyValueEmpty(raw) {
			return true
		}
		kind := firstNonBlank(schema.ResultType, schema.Type)
		if schema.Type == "created_time" || schema.Type == "last_edited_time" {
			kind = "date"
		}
		value, ok := ctx.readProperty(spec.target, schema, kind, false)
		if !ok {
			return false
		}
		if value != nil && value != "" {
			values = []any{value}
		}
		if schema.Type == "date" {
			if end, ok := ctx.formulaDate(raw, true); ok && end.After(v.latest) {
				v.latest = end
			}
		}
	case "multi_select":
		for field := range strings.SplitSeq(plainText(raw), ",") {
			if text := strings.TrimSpace(field); text != "" {
				values = append(values, text)
			}
			if len(values) > maxCollectionCellValues {
				return false
			}
		}
	case "person", "relation":
		kind := "u"
		if schema.Type == "relation" {
			kind = "p"
		}
		for _, id := range collectionMentionIDs(raw, kind) {
			values = append(values, []any{[]any{"‣", []any{[]any{kind, id}}}})
		}
	default:
		byGroup := spec.operator == "count_per_group" || spec.operator == "percent_per_group"
		text := propertyText(raw, schema.Type)
		if byGroup {
			text = rawPropertyText(raw)
		}
		if schema.Type == "status" && text == "" {
			text = schema.DefaultOption
		}
		if text != "" {
			values = []any{text}
		}
		if byGroup {
			group, ok := schema.StatusGroups[text]
			if !ok || spec.group == "" {
				return false
			}
			if group == spec.group {
				v.matched++
			}
		}
	}
	return v.add(ctx, spec.operator, values, raw)
}

func (v *rollupValues) add(ctx formulaEvalContext, op string, values []any, raw any) bool {
	if len(values) > 0 {
		v.filled++
	}
	if len(values)+len(v.values) > maxCollectionCellValues {
		return false
	}
	for _, value := range values {
		var key string
		switch item := value.(type) {
		case bool:
			if item {
				v.matched++
			}
			key = formulaString(item)
		case time.Time:
			key = item.Format(time.RFC3339)
			if v.target.Type == "date" && (op == "show_original" || op == "show_unique") {
				payload := datePayload(raw)
				start, end, clock, finish, ok := dateRangeFields(payload)
				if ok {
					key = strings.Join([]string{start, end, clock, finish}, "\x00")
					if !v.seen[key] || op != "show_unique" {
						v.dates = append(v.dates, payload)
					}
				} else {
					v.dates = append(v.dates, rollupDateText(item))
				}
			}
		case []any:
			kind := "u"
			if v.target.Type == "relation" {
				kind = "p"
			}
			ids := collectionMentionIDs(item, kind)
			if len(ids) != 1 {
				return false
			}
			key = ids[0]
		default:
			key = formulaString(item)
		}
		if len(key) > maxFormulaText || !ctx.spend(len(key)/16) {
			return false
		}
		v.bytes += len(key)
		if v.bytes > maxFormulaText && (op == "show_unique" || op == "show_original") {
			return false
		}
		if !v.seen[key] || op != "show_unique" {
			v.values = append(v.values, value)
		}
		v.seen[key] = true
	}
	return true
}

func (v rollupValues) aggregate(op string) (rollupResult, bool) {
	result := rollupResult{target: v.target}
	var count int
	switch op {
	case "show_original", "show_unique":
		result.value = v.values
		result.dates = v.dates
		return result, true
	case "count", "count_all":
		count = v.rows
	case "count_values":
		count = len(v.values)
	case "unique", "count_unique", "count_unique_values":
		count = len(v.seen)
	case "empty", "count_empty", "percent_empty":
		count = v.rows - v.filled
	case "not_empty", "count_not_empty", "percent_not_empty":
		count = v.filled
	case "checked", "unchecked", "percent_checked", "percent_unchecked":
		for _, value := range v.values {
			if _, ok := value.(bool); !ok {
				return result, false
			}
		}
		count = v.matched
		if op == "unchecked" || op == "percent_unchecked" {
			count = v.rows - count
		}
	case "count_per_group", "percent_per_group":
		if v.rows > 0 && v.target.Type != "status" {
			return result, false
		}
		count = v.matched
	case "earliest_date", "latest_date", "date_range":
		var first time.Time
		for _, item := range v.values {
			date, ok := item.(time.Time)
			if !ok {
				return result, false
			}
			if first.IsZero() || date.Before(first) {
				first = date
			}
			if date.After(v.latest) {
				v.latest = date
			}
		}
		if first.IsZero() {
			return result, true
		}
		result.value = first
		if op == "latest_date" {
			result.value = v.latest
		}
		if op == "date_range" {
			result.end = v.latest
		}
		return result, true
	case "sum", "average", "median", "min", "max", "range":
		if op != "sum" && len(v.values) == 0 {
			return result, true
		}
		n, ok := aggregateNumbers(v.values, op)
		result.value = n
		return result, ok
	default:
		return result, false
	}
	n := float64(count)
	if strings.HasPrefix(op, "percent_") {
		if v.rows == 0 {
			return result, true
		}
		n /= float64(v.rows)
	}
	result.value = n
	return result, true
}

func aggregateNumbers(values []any, op string) (float64, bool) {
	if len(values) == 0 {
		return 0, op == "sum"
	}
	numbers := make([]float64, len(values))
	sum := 0.0
	for i, item := range values {
		n, ok := item.(float64)
		if !ok {
			return 0, false
		}
		sum += n
		numbers[i] = n
	}
	switch op {
	case "average":
		sum /= float64(len(numbers))
	case "median":
		slices.Sort(numbers)
		i := len(numbers) / 2
		sum = numbers[i]
		if len(numbers)%2 == 0 {
			sum = sum/2 + numbers[i-1]/2
		}
	case "min":
		sum = slices.Min(numbers)
	case "max":
		sum = slices.Max(numbers)
	case "range":
		sum = slices.Max(numbers) - slices.Min(numbers)
	}
	return sum, !math.IsInf(sum, 0) && !math.IsNaN(sum)
}
