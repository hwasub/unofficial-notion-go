package notion

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"time"
)

func renderCollectionComputedProperty(value any, schema collectionProperty, rm recordMap, input RenderInput) string {
	resultType := strings.ToLower(strings.TrimSpace(schema.ResultType))
	if rendered := renderCollectionStructuredComputedValue(value, resultType, schema, rm, input); rendered != "" {
		return rendered
	}
	switch resultType {
	case "number":
		return renderCollectionNumber(plainText(value), schema.NumberFormat)
	case "date":
		return renderCollectionDate(value, rm, input)
	case "checkbox", "boolean":
		return renderCollectionCheckbox(plainText(value), input)
	case "person", "people", "created_by", "last_edited_by":
		return renderCollectionPeople(value, rm, input)
	case "relation":
		return renderCollectionRelation(value, rm, input)
	case "file", "files":
		return renderCollectionFiles(value, rm, input)
	case "url":
		return renderCollectionURL(plainText(value))
	case "email":
		return renderEmailLink(plainText(value))
	case "phone_number":
		return renderPhoneLink(plainText(value))
	case "select", "multi_select", "status":
		return renderCollectionPills(collectionPlainValues(value), schema)
	case "string", "text", "title":
		return richTextWithResolver(value, notionMentionResolver(rm, input))
	}
	rendered := richTextWithResolver(value, notionMentionResolver(rm, input))
	if rendered == "" {
		return ""
	}
	text := plainText(value)
	if text != "" {
		if formatted := renderCollectionNumber(text, schema.NumberFormat); formatted != "" {
			return formatted
		}
	}
	return rendered
}

func renderCollectionStructuredComputedValue(value any, resultType string, schema collectionProperty, rm recordMap, input RenderInput) string {
	if items, ok := computedListItems(value); ok {
		return renderCollectionComputedList(items, resultType, schema, rm, input)
	}
	if payload, payloadType, ok := computedValuePayload(value); ok {
		if payloadType != "" {
			resultType = payloadType
		}
		if items, ok := computedListItems(payload); ok {
			return renderCollectionComputedList(items, resultType, schema, rm, input)
		}
		return renderCollectionComputedSingleValue(payload, resultType, schema, rm, input)
	}
	return ""
}

func renderCollectionComputedList(items []any, resultType string, schema collectionProperty, rm recordMap, input RenderInput) string {
	if len(items) == 0 {
		return ""
	}
	items = items[:min(len(items), maxCollectionCellValues)]
	switch strings.ToLower(strings.TrimSpace(resultType)) {
	case "select", "multi_select", "status":
		labels := make([]string, 0, len(items))
		for _, item := range items {
			payload := item
			if unwrapped, _, ok := computedValuePayload(item); ok {
				payload = unwrapped
			}
			if text := computedPlainText(payload); text != "" && len(labels) < maxCollectionCellValues {
				labels = append(labels, collectionPlainValuesFromText(text)...)
			}
		}
		labels = labels[:min(len(labels), maxCollectionCellValues)]
		return renderCollectionPills(labels, schema)
	}
	rendered := make([]string, 0, len(items))
	for _, item := range items {
		itemType := resultType
		payload := item
		if unwrapped, payloadType, ok := computedValuePayload(item); ok {
			payload = unwrapped
			if payloadType != "" {
				itemType = payloadType
			}
		}
		value := renderCollectionComputedSingleValue(payload, itemType, schema, rm, input)
		if value != "" {
			rendered = append(rendered, value)
		}
	}
	if len(rendered) == 0 {
		return ""
	}
	return `<span class="notion-property-rollup-list">` + strings.Join(rendered, `<span class="notion-property-rollup-separator">,</span>`) + `</span>`
}

func renderCollectionComputedSingleValue(value any, resultType string, schema collectionProperty, rm recordMap, input RenderInput) string {
	resultType = strings.ToLower(strings.TrimSpace(resultType))
	switch resultType {
	case "number":
		if number, ok := numberValue(value); ok {
			return `<span class="notion-property-number">` + html.EscapeString(formatCollectionNumber(number, schema.NumberFormat)) + `</span>`
		}
		return renderCollectionNumber(computedPlainText(value), schema.NumberFormat)
	case "date":
		return renderCollectionDate(value, rm, input)
	case "checkbox", "boolean":
		if checked, ok := value.(bool); ok {
			return renderCollectionCheckbox(strconv.FormatBool(checked), input)
		}
		return renderCollectionCheckbox(computedPlainText(value), input)
	case "person", "people", "created_by", "last_edited_by":
		return renderCollectionPeople(value, rm, input)
	case "relation":
		return renderCollectionRelation(value, rm, input)
	case "file", "files":
		return renderCollectionFiles(value, rm, input)
	case "url":
		return renderCollectionURL(computedPlainText(value))
	case "email":
		return renderEmailLink(computedPlainText(value))
	case "phone_number":
		return renderPhoneLink(computedPlainText(value))
	case "select", "multi_select", "status":
		return renderCollectionPills(collectionPlainValuesFromText(computedPlainText(value)), schema)
	case "unique_id":
		return renderCollectionUniqueID(computedPlainText(value), schema)
	case "string", "text", "title", "rich_text":
		if rich := richTextWithResolver(value, notionMentionResolver(rm, input)); rich != "" {
			return rich
		}
		return html.EscapeString(computedPlainText(value))
	default:
		if rich := richTextWithResolver(value, notionMentionResolver(rm, input)); rich != "" {
			return rich
		}
		text := computedPlainText(value)
		if text == "" {
			return ""
		}
		return html.EscapeString(text)
	}
}

func renderCollectionFormulaResult(value any, schema collectionProperty, rm recordMap, input RenderInput) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case bool:
		return renderCollectionCheckbox(strconv.FormatBool(typed), input)
	case float64:
		return `<span class="notion-property-number">` + html.EscapeString(formatCollectionNumber(typed, schema.NumberFormat)) + `</span>`
	case int:
		return `<span class="notion-property-number">` + html.EscapeString(formatCollectionNumber(float64(typed), schema.NumberFormat)) + `</span>`
	case time.Time:
		return renderCollectionDate(typed.Format(time.RFC3339), rm, input)
	case string:
		switch strings.ToLower(strings.TrimSpace(schema.ResultType)) {
		case "number":
			return renderCollectionNumber(typed, schema.NumberFormat)
		case "checkbox", "boolean":
			return renderCollectionCheckbox(typed, input)
		case "date":
			return renderCollectionDate(typed, rm, input)
		case "select", "multi_select", "status":
			return renderCollectionPills(collectionPlainValuesFromText(typed), schema)
		case "url":
			return renderCollectionURL(typed)
		case "email":
			return renderEmailLink(typed)
		case "phone_number":
			return renderPhoneLink(typed)
		default:
			return html.EscapeString(typed)
		}
	default:
		return renderCollectionComputedSingleValue(typed, schema.ResultType, schema, rm, input)
	}
}

// maxFormulaDepth bounds formula AST recursion. The AST comes from the
// (untrusted) record map, so a deeply nested formula must not be able to
// overflow the stack.
const maxFormulaDepth = 64

// Limits on what formulas may compute. A formula runs for every row, and the
// record map can hold one of any size.
const (
	maxFormulaWork  = 10_000_000 // units of about 0.1 µs, for one RenderPage call
	maxFormulaText  = 64 << 10   // bytes of any string a formula handles
	maxFormulaDates = 1e9        // units dateAdd accepts

	maxFormulaPattern       = 1000 // bytes of a regular expression
	maxFormulaPatternSteps  = 2000 // instructions it compiles to
	maxFormulaPatternGroups = 32
)

// spend records n units of work and reports whether the page may do more.
func (ctx formulaEvalContext) spend(n int) bool {
	if ctx.scratch == nil {
		return true
	}
	if ctx.scratch.formulaWork < maxFormulaWork {
		ctx.scratch.formulaWork += n
	}
	return ctx.scratch.formulaWork < maxFormulaWork
}

type formulaEvalContext struct {
	row     block
	coll    collection
	now     time.Time
	depth   int
	scratch *renderScratch
}

func evalCollectionFormula(formula map[string]any, row block, coll collection, scratch *renderScratch) (any, bool) {
	location := time.UTC
	if scratch != nil && scratch.location != nil {
		location = scratch.location
	}
	return evalCollectionFormulaNode(formula, formulaEvalContext{
		row:     row,
		coll:    coll,
		now:     time.Now().In(location),
		scratch: scratch,
	})
}

func evalCollectionFormulaNode(node any, ctx formulaEvalContext) (any, bool) {
	if ctx.depth > maxFormulaDepth || !ctx.spend(1) {
		return nil, false
	}
	ctx.depth++
	value, ok := evalCollectionFormulaNodeValue(node, ctx)
	if text, isText := value.(string); isText && (!ctx.spend(len(text)/256) || len(text) > maxFormulaText) {
		return nil, false
	}
	return value, ok
}

func evalCollectionFormulaNodeValue(node any, ctx formulaEvalContext) (any, bool) {
	data, ok := node.(map[string]any)
	if !ok {
		// A node that is not an object stands for itself. Only single values
		// do: a list would be handed on at any size without being counted.
		switch node.(type) {
		case string, float64, bool, json.Number:
			return node, true
		}
		return nil, false
	}
	switch strings.ToLower(stringValue(data["type"])) {
	case "symbol":
		switch strings.ToLower(stringValue(data["name"])) {
		case "true":
			return true, true
		case "false":
			return false, true
		default:
			return nil, false
		}
	case "constant":
		switch data["value"].(type) {
		case map[string]any, []any:
			return nil, false
		}
		value := formulaRawString(data["value"])
		switch strings.ToLower(firstNonBlank(stringValue(data["value_type"]), stringValue(data["result_type"]))) {
		case "number":
			number, err := strconv.ParseFloat(value, 64)
			return number, err == nil
		case "checkbox", "boolean":
			return formulaBool(value), true
		default:
			return value, true
		}
	case "property":
		return evalCollectionFormulaProperty(data, ctx)
	case "function", "operator":
		return evalCollectionFormulaFunction(data, ctx)
	default:
		return nil, false
	}
}

func formulaRawString(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func evalCollectionFormulaProperty(data map[string]any, ctx formulaEvalContext) (any, bool) {
	propertyID := stringValue(data["id"])
	if propertyID == "" {
		return nil, false
	}
	value := ctx.row.Properties[propertyID]
	schema := ctx.coll.Schema[propertyID]
	resultType := strings.ToLower(firstNonBlank(stringValue(data["result_type"]), schema.ResultType, schema.Type))
	// Reading a property costs its length each time, however little of it the
	// formula goes on to use.
	text := plainText(value)
	if !ctx.spend(len(text) / 64) {
		return nil, false
	}
	if value == nil || strings.TrimSpace(text) == "" {
		switch schema.Type {
		case "created_time":
			value = blockTimestampValue(ctx.row.CreatedTime, ctx.now.Location())
		case "last_edited_time":
			value = blockTimestampValue(ctx.row.LastEditedTime, ctx.now.Location())
		default:
			return nil, resultType == "text" || resultType == "string"
		}
		text = plainText(value)
	}
	switch resultType {
	case "number":
		number, ok := formulaNumber(text)
		return number, ok
	case "checkbox", "boolean":
		return formulaBool(text), true
	case "date":
		if date, ok := formulaDate(value, false); ok {
			return date, true
		}
		return nil, false
	default:
		return text, true
	}
}

func evalCollectionFormulaFunction(data map[string]any, ctx formulaEvalContext) (any, bool) {
	args, _ := anySlice(data["args"])
	arg := func(index int) (any, bool) {
		if index < 0 || index >= len(args) {
			return nil, false
		}
		return evalCollectionFormulaNode(args[index], ctx)
	}
	name := strings.TrimSpace(stringValue(data["name"]))
	switch name {
	case "if":
		condition, ok := arg(0)
		if !ok {
			return nil, false
		}
		if formulaTruthy(condition) {
			return arg(1)
		}
		return arg(2)
	case "and":
		left, okLeft := arg(0)
		right, okRight := arg(1)
		return formulaTruthy(left) && formulaTruthy(right), okLeft && okRight
	case "or":
		left, okLeft := arg(0)
		right, okRight := arg(1)
		return formulaTruthy(left) || formulaTruthy(right), okLeft && okRight
	case "not":
		value, ok := arg(0)
		return !formulaTruthy(value), ok
	case "equal":
		left, okLeft := arg(0)
		right, okRight := arg(1)
		return formulaString(left) == formulaString(right), okLeft && okRight
	case "unequal":
		left, okLeft := arg(0)
		right, okRight := arg(1)
		return formulaString(left) != formulaString(right), okLeft && okRight
	case "larger", "largerEq", "smaller", "smallerEq":
		leftRaw, okLeft := arg(0)
		rightRaw, okRight := arg(1)
		left, leftOK := formulaComparable(leftRaw)
		right, rightOK := formulaComparable(rightRaw)
		if !okLeft || !okRight || !leftOK || !rightOK {
			return nil, false
		}
		switch name {
		case "larger":
			return left > right, true
		case "largerEq":
			return left >= right, true
		case "smaller":
			return left < right, true
		default:
			return left <= right, true
		}
	case "add":
		left, okLeft := arg(0)
		right, okRight := arg(1)
		if !okLeft || !okRight {
			return nil, false
		}
		_, leftText := left.(string)
		_, rightText := right.(string)
		if !leftText && !rightText {
			if leftNumber, ok := formulaNumber(left); ok {
				rightNumber, rightOK := formulaNumber(right)
				if !rightOK {
					return nil, false
				}
				return formulaFiniteNumber(leftNumber + rightNumber)
			}
		}
		return formulaString(left) + formulaString(right), true
	case "subtract", "multiply", "divide", "mod", "pow":
		leftRaw, okLeft := arg(0)
		rightRaw, okRight := arg(1)
		left, leftOK := formulaNumber(leftRaw)
		right, rightOK := formulaNumber(rightRaw)
		if !okLeft || !okRight || !leftOK || !rightOK {
			return nil, false
		}
		var result float64
		switch name {
		case "subtract":
			result = left - right
		case "multiply":
			result = left * right
		case "divide":
			if right == 0 {
				return nil, false
			}
			result = left / right
		case "mod":
			if right == 0 {
				return nil, false
			}
			// math.Mod matches the JS % remainder of Notion's engine: the
			// result takes the dividend's sign.
			result = math.Mod(left, right)
		default:
			result = math.Pow(left, right)
		}
		return formulaFiniteNumber(result)
	case "unaryMinus", "unaryPlus", "toNumber", "abs", "sqrt", "cbrt", "floor", "ceil", "round", "sign", "exp", "ln", "log2", "log10":
		valueRaw, okValue := arg(0)
		value, valueOK := formulaNumber(valueRaw)
		if !okValue || !valueOK {
			return nil, false
		}
		var result float64
		switch name {
		case "unaryMinus":
			result = -value
		case "unaryPlus", "toNumber":
			result = value
		case "abs":
			result = math.Abs(value)
		case "sqrt":
			result = math.Sqrt(value)
		case "cbrt":
			result = math.Cbrt(value)
		case "exp":
			result = math.Exp(value)
		case "ln":
			result = math.Log(value)
		case "log2":
			result = math.Log2(value)
		case "log10":
			result = math.Log10(value)
		case "sign":
			if value != 0 {
				result = math.Copysign(1, value)
			}
		case "floor":
			result = math.Floor(value)
		case "ceil":
			result = math.Ceil(value)
		default:
			// JS Math.round half-up semantics (Notion's engine), which differs
			// from Go's math.Round for negative halves: round(-0.5) is -0.
			result = math.Floor(value + 0.5)
		}
		return formulaFiniteNumber(result)
	case "min", "max":
		if len(args) == 0 {
			return nil, false
		}
		best := 0.0
		for i := range args {
			valueRaw, okValue := arg(i)
			value, valueOK := formulaNumber(valueRaw)
			if !okValue || !valueOK {
				return nil, false
			}
			if i == 0 || (name == "min" && value < best) || (name == "max" && value > best) {
				best = value
			}
		}
		return best, true
	case "concat", "join":
		var b strings.Builder
		separator := ""
		for i := range args {
			value, ok := arg(i)
			if !ok {
				return nil, false
			}
			if name == "join" && i == 0 {
				separator = formulaString(value)
				continue
			}
			if name == "join" && i > 1 {
				b.WriteString(separator)
			}
			b.WriteString(formulaString(value))
			if b.Len() > maxFormulaText {
				return nil, false
			}
		}
		return b.String(), true
	case "contains":
		value, okValue := arg(0)
		part, okPart := arg(1)
		return strings.Contains(formulaString(value), formulaString(part)), okValue && okPart
	case "slice":
		value, okValue := arg(0)
		startRaw, okStart := arg(1)
		start, startOK := formulaNumber(startRaw)
		if !okValue || !okStart || !startOK {
			return nil, false
		}
		text := []rune(formulaString(value))
		from, to := formulaSliceIndex(start, len(text)), len(text)
		if len(args) > 2 {
			endRaw, okEnd := arg(2)
			end, endOK := formulaNumber(endRaw)
			if !okEnd || !endOK {
				return nil, false
			}
			to = formulaSliceIndex(end, len(text))
		}
		return string(text[min(from, to):to]), true
	case "empty":
		value, ok := arg(0)
		if !ok {
			// A property without a value has no result of its type.
			node, _ := args0(args).(map[string]any)
			return true, strings.EqualFold(stringValue(node["type"]), "property")
		}
		switch typed := value.(type) {
		case nil:
			return true, true
		case string:
			return typed == "", true
		case float64:
			return typed == 0, true
		case time.Time:
			return false, true
		default:
			return nil, false
		}
	case "length":
		value, ok := arg(0)
		return float64(len([]rune(formulaString(value)))), ok
	case "replace", "replaceAll":
		value, okValue := arg(0)
		pattern, okPattern := arg(1)
		replacement, okReplacement := arg(2)
		if !okValue || !okPattern || !okReplacement {
			return nil, false
		}
		text := formulaString(value)
		compiled := ctx.formulaRegexp(formulaString(pattern), text)
		if compiled.re == nil {
			return nil, false
		}
		matches := -1
		if name == "replace" {
			matches = 1
		}
		return ctx.formulaReplace(compiled, text, formulaString(replacement), matches)
	case "test":
		value, okValue := arg(0)
		pattern, okPattern := arg(1)
		if !okValue || !okPattern {
			return nil, false
		}
		text := formulaString(value)
		re := ctx.formulaRegexp(formulaString(pattern), text).re
		return re != nil && re.MatchString(text), re != nil
	case "format":
		value, ok := arg(0)
		if !ok {
			return nil, false
		}
		if date, ok := value.(time.Time); ok {
			return date.Format("Jan 2, 2006"), true
		}
		return formulaString(value), true
	case "now":
		return ctx.now, true
	case "hour", "minute", "date", "year", "timestamp", "start":
		value, ok := arg(0)
		date, dateOK := value.(time.Time)
		if !ok || !dateOK {
			return nil, false
		}
		switch name {
		case "hour":
			return float64(date.Hour()), true
		case "minute":
			return float64(date.Minute()), true
		case "date":
			return float64(date.Day()), true
		case "year":
			return float64(date.Year()), true
		case "timestamp":
			return float64(date.UnixMilli()), true
		default:
			return date, true
		}
	case "end":
		if node, ok := args0(args).(map[string]any); ok && strings.EqualFold(stringValue(node["type"]), "property") {
			if date, ok := formulaDate(ctx.row.Properties[stringValue(node["id"])], true); ok {
				return date, true
			}
		}
		value, ok := arg(0)
		date, dateOK := value.(time.Time)
		return date, ok && dateOK
	case "fromTimestamp":
		value, ok := arg(0)
		number, numberOK := formulaNumber(value)
		if !ok || !numberOK || math.Abs(number) > maxFormulaTimestamp {
			return nil, false
		}
		return formulaDateInRange(time.UnixMilli(int64(number)).In(ctx.now.Location()))
	case "dateBetween":
		leftRaw, okLeft := arg(0)
		rightRaw, okRight := arg(1)
		unitRaw, okUnit := arg(2)
		left, leftOK := leftRaw.(time.Time)
		right, rightOK := rightRaw.(time.Time)
		if !okLeft || !okRight || !okUnit || !leftOK || !rightOK {
			return nil, false
		}
		return formulaDateBetween(left, right, formulaString(unitRaw)), true
	case "dateSubtract", "dateAdd":
		dateRaw, okDate := arg(0)
		numberRaw, okNumber := arg(1)
		unitRaw, okUnit := arg(2)
		date, dateOK := dateRaw.(time.Time)
		number, numberOK := formulaNumber(numberRaw)
		if !okDate || !okNumber || !okUnit || !dateOK || !numberOK {
			return nil, false
		}
		if name == "dateSubtract" {
			number = -number
		}
		return formulaDateAdd(date, number, formulaString(unitRaw))
	case "formatDate":
		dateRaw, okDate := arg(0)
		formatRaw, okFormat := arg(1)
		date, dateOK := dateRaw.(time.Time)
		if !okDate || !okFormat || !dateOK {
			return nil, false
		}
		return formulaFormatDate(date, formulaString(formatRaw)), true
	default:
		return nil, false
	}
}

// formulaFiniteNumber rejects NaN and ±Inf results so degenerate math
// (overflow, huge exponents) degrades to Notion's precomputed value instead of
// rendering "+Inf".
func formulaFiniteNumber(value float64) (any, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, false
	}
	return value, true
}

func formulaNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case int:
		return float64(typed), true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case string:
		parsed, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(typed), ",", ""), 64)
		return parsed, err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0)
	default:
		return numberValue(value)
	}
}

func formulaString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return formatFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case time.Time:
		return typed.Format("Jan 2, 2006 3:04 PM")
	default:
		return computedPlainText(typed)
	}
}

func formulaTruthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.TrimSpace(typed) != "" && strings.ToLower(strings.TrimSpace(typed)) != "false"
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case time.Time:
		return !typed.IsZero()
	default:
		return value != nil
	}
}

func formulaBool(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return normalized == "yes" || normalized == "true" || normalized == "checked" || normalized == "1"
}

func formulaDate(value any, end bool) (time.Time, bool) {
	if _, start, finish := richTextDateRangeMention(value, englishDateLayouts); start != "" {
		dateValue := start
		if end && finish != "" {
			dateValue = finish
		}
		return parseFormulaDate(dateValue, "")
	}
	start, finish, startTime, endTime, ok := dateRangeFields(value)
	if !ok {
		if text := strings.TrimSpace(computedPlainText(value)); text != "" {
			return parseFormulaDate(text, "")
		}
		return time.Time{}, false
	}
	dateValue := start
	timeValue := startTime
	if end && finish != "" {
		dateValue = finish
		timeValue = endTime
	}
	return parseFormulaDate(dateValue, timeValue)
}

func parseFormulaDate(dateValue string, timeValue string) (time.Time, bool) {
	dateValue = strings.TrimSpace(dateValue)
	timeValue = strings.TrimSpace(timeValue)
	if dateValue == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339, dateValue); err == nil {
		// Keep the value's own offset: converting to UTC here would shift the
		// rendered wall-clock time (and hour()/minute()) away from what Notion
		// shows for the same property.
		return parsed, true
	}
	if timeValue != "" {
		if parsed, err := time.ParseInLocation("2006-01-02 15:04", dateValue+" "+timeValue, time.UTC); err == nil {
			return parsed, true
		}
	}
	if parsed, err := time.ParseInLocation("2006-01-02", dateValue, time.UTC); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

// formulaDateBetween counts the whole units from right to left.
func formulaDateBetween(left time.Time, right time.Time, unit string) float64 {
	diff := left.Sub(right)
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "years", "year":
		return float64(monthsBetween(left, right) / 12)
	case "quarters", "quarter":
		return float64(monthsBetween(left, right) / 3)
	case "months", "month":
		return float64(monthsBetween(left, right))
	case "weeks", "week":
		return math.Trunc(diff.Hours() / (24 * 7))
	case "hours", "hour":
		return math.Trunc(diff.Hours())
	case "minutes", "minute":
		return math.Trunc(diff.Minutes())
	default:
		return math.Trunc(diff.Hours() / 24)
	}
}

func monthsBetween(left time.Time, right time.Time) int {
	if left.Before(right) {
		return -monthsBetween(right, left)
	}
	left = left.In(right.Location())
	months := (left.Year()-right.Year())*12 + int(left.Month()) - int(right.Month())
	if addMonths(right, months).After(left) {
		months--
	}
	return months
}

// addMonths keeps the day of the month, or takes the last day of a month that
// is shorter: a month after January 31 is February 28.
func addMonths(date time.Time, months int) time.Time {
	moved := date.AddDate(0, months, 0)
	if moved.Day() != date.Day() {
		return moved.AddDate(0, 0, -moved.Day())
	}
	return moved
}

func formulaDateAdd(date time.Time, amount float64, unit string) (any, bool) {
	if math.Abs(amount) > maxFormulaDates {
		return nil, false
	}
	whole := int(amount)
	elapsed := func(unit time.Duration) (any, bool) {
		duration := amount * float64(unit)
		if math.Abs(duration) >= math.MaxInt64 {
			return nil, false
		}
		return formulaDateInRange(date.Add(time.Duration(duration)))
	}
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "years", "year":
		return formulaDateInRange(addMonths(date, whole*12))
	case "quarters", "quarter":
		return formulaDateInRange(addMonths(date, whole*3))
	case "months", "month":
		return formulaDateInRange(addMonths(date, whole))
	case "weeks", "week":
		return formulaDateInRange(date.AddDate(0, 0, whole*7))
	case "hours", "hour":
		return elapsed(time.Hour)
	case "minutes", "minute":
		return elapsed(time.Minute)
	default:
		return formulaDateInRange(date.AddDate(0, 0, whole))
	}
}

// maxFormulaTimestamp is the largest time a JavaScript date holds, in
// milliseconds.
const maxFormulaTimestamp = 8.64e15

// formulaDateInRange rejects dates that have no four-digit year.
func formulaDateInRange(date time.Time) (any, bool) {
	if year := date.Year(); year < 1 || year > 9999 {
		return nil, false
	}
	return date, true
}

func args0(args []any) any {
	if len(args) == 0 {
		return nil
	}
	return args[0]
}

// formulaComparable returns the order of a number or a date.
func formulaComparable(value any) (float64, bool) {
	if date, ok := value.(time.Time); ok {
		return float64(date.UnixMilli()), true
	}
	return formulaNumber(value)
}

// formulaSliceIndex resolves a position as JavaScript does: a negative one
// counts from the end.
func formulaSliceIndex(position float64, length int) int {
	if position < 0 {
		position += float64(length)
	}
	return int(min(max(position, 0), float64(length)))
}

// formulaMatches returns up to n matches of re in text, or all when n is
// negative. Finding one match can take a look at the whole text, so finding
// all of them takes up to their number times its length: "a+b|a" over a text
// of "a" does. What formulaRegexp counted pays for the first few matches of a
// long text and some hundred of a short one. Further matches are found in
// batches that are paid for before they are looked for.
func (ctx formulaEvalContext) formulaMatches(pattern formulaPattern, text string, n int) ([][]int, bool) {
	cost := max(len(text)*pattern.steps/8, 1) // of one match at worst
	batch := max(formulaFreeMatchWork/cost, 16)
	for {
		if n >= 0 && n <= batch {
			return pattern.re.FindAllStringSubmatchIndex(text, n), true
		}
		matches := pattern.re.FindAllStringSubmatchIndex(text, batch)
		if len(matches) < batch {
			return matches, true
		}
		batch *= 4
		if !ctx.spend(min(batch, maxFormulaWork/cost+1) * cost) {
			return nil, false
		}
	}
}

// formulaFreeMatchWork is the work on matches that a call may do beyond what
// one pass over the text costs.
const formulaFreeMatchWork = 100_000

// formulaReplace replaces up to n matches, or all when n is negative. It gives
// up once the result is longer than a formula may handle, or the matches take
// more work than the page may do.
func (ctx formulaEvalContext) formulaReplace(pattern formulaPattern, text string, replacement string, n int) (any, bool) {
	matches, ok := ctx.formulaMatches(pattern, text, n)
	if !ok {
		return nil, false
	}
	re := pattern.re
	var out []byte
	end := 0
	for _, match := range matches {
		out = append(out, text[end:match[0]]...)
		// Each "$" can insert a match, so check before it is expanded.
		if len(out)+len(replacement)+strings.Count(replacement, "$")*(match[1]-match[0]) > maxFormulaText {
			return nil, false
		}
		out = re.ExpandString(out, replacement, text, match)
		end = match[1]
	}
	return string(append(out, text[end:]...)), true
}

// maxFormatDatePattern bounds formatDate pattern length; the pattern comes
// from the untrusted record map.
const maxFormatDatePattern = 64

// momentTokens maps Notion's moment/Luxon-style format tokens to formatted
// output, longest match first per letter family. Both d/D mean day-of-month
// here (Notion patterns use either case). Go has no single-digit 24-hour
// token, so H renders zero-padded like HH.
var momentTokens = []struct {
	token  string
	layout string
}{
	{"dddd", "Monday"},
	{"ddd", "Mon"},
	{"dd", "02"},
	{"d", "2"},
	{"DD", "02"},
	{"D", "2"},
	{"MMMM", "January"},
	{"MMM", "Jan"},
	{"MM", "01"},
	{"M", "1"},
	{"YYYY", "2006"},
	{"yyyy", "2006"},
	{"YY", "06"},
	{"yy", "06"},
	{"HH", "15"},
	{"H", "15"},
	{"hh", "03"},
	{"h", "3"},
	{"mm", "04"},
	{"m", "4"},
	{"ss", "05"},
	{"s", "5"},
	{"A", "PM"},
	{"a", "pm"},
}

// formulaFormatDate renders a date through a Notion formatDate pattern by
// substituting recognized tokens directly (never via a Go layout string, so
// literal text can not be misread as layout tokens). Bracketed text passes
// through verbatim, moment-style. Patterns with no recognized token at all
// fall back to the default "Jan 2, 2006".
func formulaFormatDate(date time.Time, pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || len(pattern) > maxFormatDatePattern {
		return date.Format("Jan 2, 2006")
	}
	var b strings.Builder
	matched := false
	runes := []rune(pattern)
	for i := 0; i < len(runes); {
		if runes[i] == '[' {
			end := i + 1
			for end < len(runes) && runes[end] != ']' {
				end++
			}
			b.WriteString(string(runes[i+1 : end]))
			if end < len(runes) {
				end++
			}
			i = end
			continue
		}
		token := matchMomentToken(runes[i:])
		if token >= 0 {
			b.WriteString(date.Format(momentTokens[token].layout))
			i += len(momentTokens[token].token)
			matched = true
			continue
		}
		b.WriteRune(runes[i])
		i++
	}
	if !matched {
		return date.Format("Jan 2, 2006")
	}
	return b.String()
}

// matchMomentToken returns the index of the longest momentTokens entry that
// prefixes rest, or -1. Tokens are ASCII, so rune positions equal byte counts.
func matchMomentToken(rest []rune) int {
	for i, candidate := range momentTokens {
		token := []rune(candidate.token)
		if len(token) > len(rest) {
			continue
		}
		if string(rest[:len(token)]) == candidate.token {
			return i
		}
	}
	return -1
}

func computedListItems(value any) ([]any, bool) {
	if data, ok := value.(map[string]any); ok {
		for _, key := range []string{"array", "values", "results", "items"} {
			if items, ok := anySlice(data[key]); ok {
				return items, true
			}
		}
		if strings.EqualFold(stringValue(data["type"]), "array") {
			if items, ok := anySlice(data["value"]); ok {
				return items, true
			}
		}
	}
	items, ok := anySlice(value)
	if !ok || richTextArray(items) {
		return nil, false
	}
	return items, true
}

func computedValuePayload(value any) (any, string, bool) {
	data, ok := value.(map[string]any)
	if !ok {
		return nil, "", false
	}
	payloadType := strings.ToLower(strings.TrimSpace(stringValue(data["type"])))
	if key := computedPayloadKey(data); key != "" {
		return normalizeComputedPayload(data[key], payloadType)
	}
	if payloadType == "date" {
		if _, ok := data["start_date"]; ok {
			return data, payloadType, true
		}
		if _, ok := data["start"]; ok {
			return data, payloadType, true
		}
	}
	return nil, "", false
}

// computedPayloadKey returns the key that holds a computed value's payload.
func computedPayloadKey(data map[string]any) string {
	payloadType := strings.ToLower(strings.TrimSpace(stringValue(data["type"])))
	for _, key := range append([]string{"value", "result"}, computedTypedPayloadKeys(payloadType)...) {
		if _, exists := data[key]; exists {
			return key
		}
	}
	return ""
}

func normalizeComputedPayload(payload any, payloadType string) (any, string, bool) {
	switch payloadType {
	case "formula", "rollup":
		if inner, innerType, ok := computedValuePayload(payload); ok {
			return inner, innerType, true
		}
	case "array":
		if items, ok := computedListItems(payload); ok {
			return items, payloadType, true
		}
	}
	return payload, payloadType, true
}

func computedTypedPayloadKeys(payloadType string) []string {
	switch payloadType {
	case "array":
		return []string{"array"}
	case "number":
		return []string{"number"}
	case "date":
		return []string{"date"}
	case "checkbox", "boolean":
		return []string{"boolean", "checkbox", "checked"}
	case "string", "text", "title":
		return []string{"string", "text", "title"}
	case "rich_text":
		return []string{"rich_text"}
	case "select", "multi_select", "status":
		return []string{"select", "multi_select", "status", "name"}
	case "person", "people", "created_by", "last_edited_by":
		return []string{"people", "person"}
	case "relation":
		return []string{"relation"}
	case "file", "files":
		return []string{"files", "file"}
	case "url":
		return []string{"url"}
	case "email":
		return []string{"email"}
	case "phone_number":
		return []string{"phone_number", "phone"}
	case "formula", "rollup":
		return []string{"formula", "rollup"}
	default:
		return nil
	}
}

func anySlice(value any) ([]any, bool) {
	items, ok := value.([]any)
	return items, ok
}

func richTextArray(items []any) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		part, ok := item.([]any)
		if !ok || len(part) == 0 {
			return false
		}
		if _, ok := part[0].(string); !ok {
			return false
		}
	}
	return true
}

// computedLabelKeys are the keys that hold the name of a computed value.
var computedLabelKeys = []string{"name", "title", "label", "plain_text", "text"}

func computedPlainText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(typed)
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return ""
		}
		return formatFloat(typed)
	case json.Number:
		return typed.String()
	case []any:
		if richTextArray(typed) {
			return plainText(typed)
		}
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := computedPlainText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		for _, key := range computedLabelKeys {
			if text := computedPlainText(typed[key]); text != "" {
				return text
			}
		}
		if date := firstNonBlank(stringValue(typed["start_date"]), stringValue(typed["start"])); date != "" {
			return date
		}
		// A payload under a label key was read above. Reading it again would
		// double the work at every level, and a date without a payload is its
		// own payload.
		key := computedPayloadKey(typed)
		if key == "" || slices.Contains(computedLabelKeys, key) {
			return ""
		}
		payload, _, _ := computedValuePayload(typed)
		return computedPlainText(payload)
	default:
		return strings.TrimSpace(fmt.Sprint(value))
	}
}

// formulaRegexpCacheSize bounds the per-render cache of compiled patterns.
const formulaRegexpCacheSize = 32

// formulaRegexp returns the pattern, compiled to run over text, or one without
// a program when it is invalid or would take too much work. Patterns repeat on every row of a
// column, so they are cached for the rest of the render.
func (ctx formulaEvalContext) formulaRegexp(pattern string, text string) formulaPattern {
	var compiled formulaPattern
	cached := false
	if ctx.scratch != nil {
		compiled, cached = ctx.scratch.formulaRegexps[pattern]
	}
	if !cached {
		compiled = compileFormulaPattern(pattern)
		if !ctx.spend(compiled.steps + len(pattern)) {
			return formulaPattern{}
		}
		if ctx.scratch != nil && len(pattern) <= maxFormulaPattern && len(ctx.scratch.formulaRegexps) < formulaRegexpCacheSize {
			if ctx.scratch.formulaRegexps == nil {
				ctx.scratch.formulaRegexps = map[string]formulaPattern{}
			}
			ctx.scratch.formulaRegexps[pattern] = compiled
		}
	}
	if compiled.re == nil || !ctx.spend(len(text)*compiled.steps/8) {
		return formulaPattern{}
	}
	return compiled
}

type formulaPattern struct {
	re    *regexp.Regexp
	steps int // length of the compiled program; matching takes up to this much per byte
}

// formulaPatternSize returns about how many instructions re compiles to,
// without compiling it.
func formulaPatternSize(re *syntax.Regexp) int {
	size := 1
	for _, sub := range re.Sub {
		size = min(size+formulaPatternSize(sub), maxFormulaWork)
	}
	switch re.Op {
	case syntax.OpLiteral:
		size += len(re.Rune)
	case syntax.OpRepeat:
		size = min(size*max(re.Min, re.Max, 1), maxFormulaWork)
	}
	return size
}

func compileFormulaPattern(pattern string) formulaPattern {
	if len(pattern) > maxFormulaPattern {
		return formulaPattern{}
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil || parsed.MaxCap() > maxFormulaPatternGroups {
		return formulaPattern{}
	}
	// "(?:aaaa…){1000}" is short and compiles to a million instructions, which
	// take 100 MiB to build. Its size shows before it is compiled.
	if steps := formulaPatternSize(parsed); steps > 4*maxFormulaPatternSteps {
		return formulaPattern{steps: steps}
	}
	program, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return formulaPattern{}
	}
	steps := len(program.Inst)
	if steps > maxFormulaPatternSteps {
		return formulaPattern{steps: steps}
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return formulaPattern{}
	}
	return formulaPattern{re: re, steps: steps}
}
