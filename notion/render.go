package notion

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/jsonsize"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// Default RenderPage input/output limits. A RenderInput field of 0 selects the
// matching default; a negative field disables that limit.
const (
	// DefaultMaxRecordMapBytes bounds the raw record map RenderPage will parse.
	DefaultMaxRecordMapBytes = 32 << 20
	// DefaultMaxBlocks bounds the number of blocks in one record map.
	DefaultMaxBlocks = 50_000
	// DefaultMaxOutputBytes bounds the rendered HTML produced for one page.
	DefaultMaxOutputBytes = 16 << 20
)

// ErrPageNotFound indicates an empty record map or a missing root page.
var ErrPageNotFound = errors.New("notion: root page not found")

// Limit errors returned by RenderPage when a RenderInput exceeds its bound.
// Callers can branch with errors.Is.
var (
	ErrRecordMapTooLarge = errors.New("notion: record map exceeds size limit")
	ErrTooManyBlocks     = errors.New("notion: record map exceeds block limit")
	ErrOutputTooLarge    = errors.New("notion: rendered output exceeds size limit")
)

// RenderInput is the complete set of inputs RenderPage needs to produce HTML for
// one Notion page. Everything the renderer trusts about asset and link
// destinations comes from here, keeping URL safety decisions with the caller.
type RenderInput struct {
	// LinkChildDatabases links nested full-page databases even without a local
	// mapping. Snapshots fetched with the same option already mark these links.
	LinkChildDatabases bool
	RecordMap          json.RawMessage   // normalized Notion record map containing the page and its blocks
	PageID             string            // ID of the page within RecordMap to render as root
	AnchorBlockIDs     []string          // extra block IDs targeted from other pages
	PagePaths          map[string]string // page ID -> URL path, used to link subpages and mentions
	PageURLs           map[string]string // page ID -> explicit caller-owned URL; takes precedence over PagePaths
	AssetURLs          map[string]string // asset key -> resolved URL for images, files, and media
	Warnings           []RenderWarning   // advisories rendered as a banner ahead of the content
	// HideTemplateAndTranscriptChildren excludes template contents and meeting
	// transcripts from the body and outline. Their block labels remain visible.
	HideTemplateAndTranscriptChildren bool
	// UnsafeRenderNotionSignedURLs emits direct Notion-hosted signed asset URLs
	// from the record map/source when AssetURLs has no caller-controlled URL.
	// This is only for local debugging and must not be enabled in production.
	UnsafeRenderNotionSignedURLs bool
	ResourceSlug                 string // first URL path segment for emitted page links (e.g. "/<slug>/<page>"); empty disables those links
	// LocalizationVersion is mixed into the render cache key so two callers whose
	// Localizers produce different UI strings for the same locale do not collide.
	// Bump it when the Localizer's string table changes; empty matches the prior behavior.
	LocalizationVersion string
	T                   Localizer // optional localizer for UI strings; nil uses English fallbacks
	// Location is the time zone for the created and edited times of database
	// rows. nil shows them in UTC, marked as such. Dates written by the page's
	// authors are shown as entered.
	Location *time.Location
	// ShowRowProperties includes visible, nonempty database properties below
	// the title when the page is a row and its parent collection is loaded.
	ShowRowProperties bool
	// Now pins the instant used by now() in formulas, at minute precision.
	// The zero value uses the current time.
	Now time.Time

	// MaxRecordMapBytes caps len(RecordMap) before parsing. 0 uses
	// DefaultMaxRecordMapBytes; a negative value disables the check. A record
	// map that would take more than eight times the cap in memory once parsed
	// is refused as well, and a page may read sixteen times the size of its
	// record map while it is rendered.
	MaxRecordMapBytes int
	// MaxBlocks caps the number of blocks after parsing. 0 uses DefaultMaxBlocks;
	// a negative value disables the check.
	MaxBlocks int
	// MaxOutputBytes caps the rendered HTML size. 0 uses DefaultMaxOutputBytes; a
	// negative value disables the cap.
	MaxOutputBytes int
}

// Localizer returns localized UI text for a key, falling back to a built-in
// English string. RenderPage callers may supply one bound to the page
// owner's locale; a nil Localizer (tests/other callers) uses the fallbacks.
//
// Localizer must return PLAIN TEXT; the renderer escapes the result before
// embedding it in HTML.
//
// The renderer currently requests these keys:
//
//	Navigation:    nav.breadcrumb
//	Blocks/UI:     notion.button, notion.copy, notion.copied,
//	               notion.copy_code, notion.download_file, notion.embed,
//	               notion.pdf, notion.person, notion.tab, notion.tabs,
//	               notion.code, notion.table, notion.toc, notion.todo, notion.toggle_details, notion.tweet,
//	               notion.untitled
//	Databases:     notion.checked, notion.database_view,
//	               notion.database_views, notion.no, notion.no_date,
//	               notion.database_private, notion.no_rows, notion.other,
//	               notion.chart_unsupported, notion.view_unsupported,
//	               notion.linked_page, notion.linked_pages,
//	               notion.no_status, notion.no_value, notion.no_property,
//	               notion.result, notion.unchecked, notion.yes
//	View names:    notion.view, notion.view_board, notion.view_calendar,
//	               notion.view_gallery, notion.view_list, notion.view_table,
//	               notion.view_timeline
//	Calculations:  notion.calc_average, notion.calc_checked, notion.calc_count,
//	               notion.calc_count_values, notion.calc_date_range,
//	               notion.calc_earliest,
//	               notion.calc_empty, notion.calc_latest, notion.calc_max,
//	               notion.calc_median, notion.calc_min, notion.calc_not_empty,
//	               notion.calc_percent_checked, notion.calc_percent_empty,
//	               notion.calc_percent_not_empty,
//	               notion.calc_percent_unchecked, notion.calc_range,
//	               notion.calc_sum, notion.calc_unchecked, notion.calc_unique
//	Dates:         notion.date_layout, notion.datetime_layout,
//	               notion.short_date_layout
//	Warnings:      notion.render_warning_title, notion.warn_fetch,
//	               notion.warn_asset_download, notion.warn_assets_truncated,
//	               notion.warn_malformed_block, notion.warn_malformed_blocks, notion.warn_blocks_truncated,
//	               notion.warn_collections_truncated
//
// The date keys ask for a time.Time.Format layout, such as "2006-01-02". A
// layout that leaves out part of the date or time is ignored.
//
// The notion.no_property label may include {property} for the field name.
// New keys may be added in minor releases. Implementations must return the
// supplied fallback for keys they do not recognize.
type Localizer func(key, fallback string) string

func (in RenderInput) t(key, fallback string) string {
	if in.T == nil {
		return fallback
	}
	return in.T(key, fallback)
}

type recordMap struct {
	deniedBlocks     map[string]bool
	deniedSources    map[string]bool
	Block            map[string]block                      `json:"block"`
	Collection       map[string]collection                 `json:"collection"`
	CollectionView   map[string]collectionView             `json:"collection_view"`
	CollectionQuery  map[string]map[string]collectionQuery `json:"collection_query"`
	Automation       map[string]automation                 `json:"automation"`
	AutomationAction map[string]automationAction           `json:"automation_action"`
	CustomEmojis     map[string]string                     `json:"custom_emojis"`
	NotionUser       map[string]notionUser                 `json:"notion_user"`
	SignedURLs       map[string]string                     `json:"signed_urls"`

	// state is shared by every copy of the recordMap within one RenderPage
	// call (recordMap is passed by value). nil, as in direct test
	// constructions, means unlimited.
	state *renderState

	// scratch holds per-render caches, shared like state; nil in direct test
	// constructions.
	scratch *renderScratch
}

// renderState bounds the work of one RenderPage call. The depth guard alone
// bounds recursion depth but not fan-out: a hostile record map with cyclic or
// repeated content references, or many blocks sharing large collection views,
// could otherwise multiply a few megabytes of JSON into gigabytes of HTML.
// Blocks and collection rows draw on separate budgets, and rendering stops at
// the next block or row once the output passes MaxOutputBytes instead of after
// the whole page is built.
type renderState struct {
	ctx       context.Context
	blocks    int
	rows      int
	out       *strings.Builder
	maxOutput int
	overflow  bool
	expanded  int // bytes of text that small references pulled in
	work      int // bytes of the record map that may still be read

	tocBuilt bool
	tocHTML  string
}

func (s *renderState) withinOutput() bool {
	if s.overflow || (s.ctx != nil && s.ctx.Err() != nil) {
		return false
	}
	if s.maxOutput > 0 && s.out != nil && s.out.Len() > s.maxOutput {
		s.overflow = true
		return false
	}
	return true
}

// spendExpansion records n bytes that a small reference, such as a mention or a
// repeated label, expanded to. Such text is built before it reaches the output,
// so it needs a limit of its own: four times the output limit, because nested
// markup is built more than once.
func (rm recordMap) spendExpansion(n int) {
	if rm.state == nil || rm.state.maxOutput <= 0 {
		return
	}
	rm.state.expanded += n
	if rm.state.expanded/4 > rm.state.maxOutput {
		rm.state.overflow = true
	}
}

// workBudget is the number of bytes that rendering a record map of the given
// size may read. The budget of blocks does not bound that: a block of any size
// can be listed, and so be read, again and again, and what is read is not
// always written. A page reads most of its record map once, and the rows of a
// database once in each view, so sixteen times its size is generous.
func workBudget(recordMapBytes int) int {
	return 16*recordMapBytes + 4<<20
}

// spendWork charges n bytes that are about to be read and reports whether they
// may be. Rendering stops once the budget is spent, and RenderPage fails as it
// does for output over its limit. A single piece of text over a quarter of the
// output limit stops it at once, before the text is escaped: escaping can make
// it five times as long.
func (rm recordMap) spendWork(n int) bool {
	if rm.state == nil {
		return true
	}
	if rm.state.maxOutput > 0 && n > rm.state.maxOutput/4 {
		rm.state.overflow = true
		return false
	}
	return rm.charge(n)
}

func (rm recordMap) charge(n int) bool {
	if rm.state == nil {
		return true
	}
	if !rm.state.withinOutput() {
		return false
	}
	rm.state.work -= n
	if rm.state.work < 0 {
		rm.state.overflow = true
		return false
	}
	return true
}

// textWork is the work that reading a rich-text value takes: its text, once
// for the text itself and once for every decoration, which may copy it, and
// the values of the decorations.
func textWork(value any) int {
	parts, ok := value.([]any)
	if !ok {
		if text, ok := value.(string); ok {
			return len(text) + 8
		}
		return 16
	}
	work := 0
	for _, part := range parts {
		work += 8
		arr, ok := part.([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		text, _ := arr[0].(string)
		work += len(text)
		if len(arr) < 2 {
			continue
		}
		decorations, _ := arr[1].([]any)
		work += max(0, len(decorations)-maxDecorations)
		for _, decoration := range decorations[:min(len(decorations), maxDecorations)] {
			work += len(text)
			item, _ := decoration.([]any)
			for _, field := range item {
				if fieldText, ok := field.(string); ok {
					work += len(fieldText)
				}
			}
		}
	}
	return work
}

// propertiesWork is textWork for all properties of a block.
func propertiesWork(properties map[string]any) (total, title int) {
	title = textWork(nil)
	for key, value := range properties {
		work := textWork(value)
		if key == "title" {
			title = work
		}
		total += work
	}
	return total, title
}

// renderScratch caches work within one RenderPage call. It is dropped with
// the render, so page data cannot pin memory across renders.
type renderScratch struct {
	now            time.Time
	zones          map[string]*time.Location
	formulaRegexps map[string]formulaPattern
	formulaWork    int
	coverSearch    int // blocks looked at in search of card covers
	elementIDs     map[string]int
	linkTargets    map[string]bool // anchors that links on the page point to; false once written
	dates          *dateLayouts
}

// uniqueElementID returns base, or base with a numeric suffix when the same
// block is rendered more than once (synced blocks, transclusions), so element
// IDs stay unique within the page.
func (rm recordMap) uniqueElementID(base string) string {
	if rm.scratch == nil {
		return base
	}
	if rm.scratch.elementIDs == nil {
		rm.scratch.elementIDs = map[string]int{}
	}
	rm.scratch.elementIDs[base]++
	if n := rm.scratch.elementIDs[base]; n > 1 {
		return base + "-" + strconv.Itoa(n)
	}
	return base
}

// spendRenderBudget reports whether one more block may be rendered, consuming
// a budget slot when it is. Rendering stops silently once the budget is
// exhausted, mirroring the depth-cap behavior.
func (rm recordMap) spendRenderBudget() bool {
	if rm.state == nil {
		return true
	}
	if !rm.state.withinOutput() || rm.state.blocks <= 0 {
		return false
	}
	rm.state.blocks--
	return true
}

// spendRows charges the rows a collection view block is about to process.
// Grouping, date bucketing, and rendering all scale with them, so the charge
// is taken before any of that work. It reports false, leaving the block
// unrendered, once the row budget or the output cap is exhausted.
func (rm recordMap) spendRows(n int) bool {
	if rm.state == nil {
		return true
	}
	if !rm.state.withinOutput() || rm.state.rows < n {
		return false
	}
	rm.state.rows -= n
	return true
}

// withinOutput reports whether rendering may keep writing: false once the
// output passes MaxOutputBytes. Row loops check it between rows.
func (rm recordMap) withinOutput() bool {
	return rm.state == nil || rm.state.withinOutput()
}

// queryRowCount is the number of row IDs a view's query lists, counting the
// ungrouped and every grouped result.
func (rm recordMap) queryRowCount(query collectionQuery) int {
	rows := len(query.CollectionGroupResults.BlockIDs)
	for _, results := range query.Results {
		if !rm.charge(8) {
			return 0
		}
		rows += len(results.BlockIDs)
	}
	return rows
}

// collectionRowRenderBudget sizes the row budget from the rows the collection
// queries list. A legitimate page renders each view's rows once, so 8x plus
// slack is generous, while blocks that repeatedly embed the same large views
// stop after a few copies.
func collectionRowRenderBudget(rm recordMap) int {
	rows := 0
	for _, byView := range rm.CollectionQuery {
		if !rm.charge(8) {
			return 0
		}
		for _, query := range byView {
			if !rm.charge(8 + len(query.Results)) {
				return 0
			}
			rows += rm.queryRowCount(query)
		}
	}
	return 8*rows + 1024
}

// blockRenderBudget sizes the render budget for a record map with blockCount
// blocks. Legitimate pages render each block about once (transclusions and
// aliases re-render a handful), so 8x plus slack is generous while keeping the
// hostile exponential case bounded to ~1k renders.
func blockRenderBudget(blockCount int) int {
	return 8*blockCount + 1024
}

// Decode each block independently. The encoded length includes nested format
// fields and content IDs that can be revisited without producing any output.
func (b *block) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	type wire block
	start := d.InputOffset()
	if d.PeekKind() != '{' {
		*b = block{invalid: true}
		return d.SkipValue()
	}
	*b = block{}
	if err := jsonv2.UnmarshalDecode(d, (*wire)(b)); err != nil {
		b.invalid = true
		var name string
		if field, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			name = field.Field[strings.LastIndexByte(field.Field, '.')+1:]
		}
		if name != "format" && name != "properties" && name != "parent_id" {
			*b = block{invalid: true}
			return nil
		}
	}
	b.bytes = int(d.InputOffset() - start)
	b.textBytes, b.titleBytes = propertiesWork(b.Properties)
	if b.Type == "external_object_instance" {
		b.objectBytes = metadataWork(b.Format) + textWork(b.Properties["source"]) + textWork(b.Properties["link"])
	}
	return nil
}

func metadataWork(v any) int {
	size := 8
	switch value := v.(type) {
	case string:
		return size + len(value)
	case map[string]any:
		for k, field := range value {
			size += len(k) + metadataWork(field)
		}
	case []any:
		for _, field := range value {
			size += metadataWork(field)
		}
	}
	return size
}

// A reference reads a title, parent and icon, but never the target's body.
// Database names and icon sources are charged separately at lookup.
func (rm recordMap) readPage(id string) (block, bool) {
	b, ok := rm.Block[id]
	if !ok {
		return block{}, false
	}
	if isDatabaseBlock(b.Type) {
		return rm.readBlock(id)
	}
	if !rm.spendWork(b.titleBytes + len(b.ParentID) + len(b.ID)) {
		return block{}, false
	}
	return b, true
}

// readBlock charges every visit to a block, including its nested metadata.
func (rm recordMap) readBlock(id string) (block, bool) {
	b, ok := rm.Block[id]
	// The encoded block already includes its text. Reserve at least its
	// full size, or the cost of copying decorated text when that is larger.
	if !ok || !rm.spendWork(b.textBytes) || !rm.charge(max(0, b.bytes-b.textBytes)) {
		return block{}, false
	}
	return b, true
}

type block struct {
	Role                    string `json:"role"`
	LinkOnly                bool   `json:"link_only"`
	bytes, textBytes        int
	titleBytes, objectBytes int
	invalid                 bool
	ParentTable             string         `json:"parent_table"`
	ID                      string         `json:"id"`
	Type                    string         `json:"type"`
	CollectionID            string         `json:"collection_id"`
	ViewIDs                 []string       `json:"view_ids"`
	ParentID                string         `json:"parent_id"`
	Properties              map[string]any `json:"properties"`
	Content                 []string       `json:"content"`
	Format                  map[string]any `json:"format"`
	CreatedTime             any            `json:"created_time"`
	LastEditedTime          any            `json:"last_edited_time"`
}

type collection struct {
	bytes       int
	Role        string                        `json:"role"`
	Cover       any                           `json:"cover"`
	Format      map[string]any                `json:"format"`
	SchemaOrder []string                      `json:"-"`
	Icon        any                           `json:"icon"`
	ID          string                        `json:"id"`
	Name        any                           `json:"name"`
	Schema      map[string]collectionProperty `json:"schema"`
}

type collectionProperty struct {
	ShowAs        map[string]any
	Rollup        rollupSpec
	CollectionID  string
	StatusGroups  map[string]string
	DefaultOption string
	DateFormat    string
	TimeFormat    string
	Name          string `json:"name"`
	Type          string `json:"type"`
	NumberFormat  string `json:"number_format"`
	ResultType    string `json:"result_type"`
	Prefix        string `json:"prefix"` // unique_id prefix ("TASK" renders as TASK-12)
	Formula       map[string]any
	OptionColors  map[string]string
	OptionValues  map[string]bool
}

// Formula arguments can dominate a database schema, even for properties
// no view uses. Decode them once, on the first evaluation in this render.
type formulaArguments func() ([]any, error)

func propertyFields(d *jsontext.Decoder, formula bool) (map[string]any, error) {
	if _, err := d.ReadToken(); err != nil {
		return nil, err
	}
	raw := make(map[string]any)
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil {
			return nil, err
		}
		name := key.String()
		var value any
		switch {
		case !formula && name == "formula2":
			err = d.SkipValue()
		case !formula && name == "formula" && d.PeekKind() == '{':
			value, err = propertyFields(d, true)
		case formula && name == "args" && d.PeekKind() == '[':
			var args json.RawMessage
			err = jsonv2.UnmarshalDecode(d, &args)
			value = formulaArguments(sync.OnceValues(func() ([]any, error) {
				var values []any
				err := json.Unmarshal(args, &values)
				return values, err
			}))
		default:
			err = jsonv2.UnmarshalDecode(d, &value)
		}
		if err != nil {
			return nil, err
		}
		raw[name] = value
	}
	_, err := d.ReadToken()
	return raw, err
}

func (p *collectionProperty) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() != '{' {
		var empty map[string]any
		return jsonv2.UnmarshalDecode(d, &empty)
	}
	raw, err := propertyFields(d, false)
	if err != nil {
		return err
	}
	p.ShowAs, _ = raw["show_as"].(map[string]any)
	p.Name = stringValue(raw["name"])
	p.DateFormat = stringValue(raw["date_format"])
	p.TimeFormat = stringValue(raw["time_format"])
	p.Type = stringValue(raw["type"])
	switch p.Type {
	case "rollup":
		p.Rollup = parseRollup(raw)
		if p.Rollup.relation == "" {
			if child, ok := raw["rollup"].(map[string]any); ok {
				p.Rollup = parseRollup(child)
			}
		}
	case "relation":
		p.CollectionID = NormalizeID(firstNonBlank(stringValue(raw["collection_id"]), pointerID(raw["collection_pointer"])))
	case "status":
		p.StatusGroups = notionrecordmap.StatusGroups(raw)
		p.DefaultOption = stringValue(raw["defaultOption"])
	}
	p.NumberFormat = firstNonBlank(stringValue(raw["number_format"]), stringValue(raw["format"]))
	p.ResultType = firstNonBlank(stringValue(raw["result_type"]), stringValue(raw["value_type"]))
	switch p.Rollup.operator {
	case "earliest_date", "latest_date", "date_range":
		p.ResultType = "date"
	}
	p.Prefix = stringValue(raw["prefix"])
	for _, kind := range []string{"unique_id", "auto_increment_id"} {
		if child, ok := raw[kind].(map[string]any); ok {
			p.Prefix = firstNonBlank(p.Prefix, stringValue(child["prefix"]))
		}
	}
	p.OptionColors = collectionOptionColors(raw["options"])
	if options, ok := raw["options"].([]any); ok {
		p.OptionValues = map[string]bool{}
		for _, value := range options {
			if option, ok := value.(map[string]any); ok {
				if label, ok := option["value"].(string); ok {
					p.OptionValues[label] = true
				}
			}
		}
	}
	if child, ok := raw["formula"].(map[string]any); ok {
		p.Formula = child
		p.ResultType = firstNonBlank(p.ResultType, stringValue(child["result_type"]), stringValue(child["value_type"]), stringValue(child["type"]))
		p.NumberFormat = firstNonBlank(p.NumberFormat, stringValue(child["number_format"]), stringValue(child["format"]))
	}
	if child, ok := raw["rollup"].(map[string]any); ok {
		p.ResultType = firstNonBlank(p.ResultType, stringValue(child["type"]), stringValue(child["result_type"]), stringValue(child["value_type"]))
		p.NumberFormat = firstNonBlank(p.NumberFormat, stringValue(child["number_format"]), stringValue(child["format"]))
	}
	return nil
}

func collectionOptionColors(value any) map[string]string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	colors := map[string]string{}
	for _, item := range items {
		option, ok := item.(map[string]any)
		if !ok {
			continue
		}
		className := collectionOptionColorClass(stringValue(option["color"]))
		if className == "" {
			continue
		}
		for _, key := range []string{"value", "name", "id"} {
			label := strings.TrimSpace(stringValue(option[key]))
			if label == "" {
				continue
			}
			colors[label] = className
			colors[strings.ToLower(label)] = className
		}
	}
	if len(colors) == 0 {
		return nil
	}
	return colors
}

func collectionOptionColorClass(value string) string {
	color := notionColorClass(value)
	if color == "" {
		return ""
	}
	if strings.HasSuffix(color, "-background") {
		return "notion-color--" + color
	}
	return "notion-color--" + color + "-background"
}

type notionUser struct {
	Role string `json:"role"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type collectionView struct {
	bytes  int
	Role   string         `json:"role"`
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Name   any            `json:"name"`
	Format map[string]any `json:"format"`
	Query  map[string]any `json:"query"`
	Query2 map[string]any `json:"query2"`
}

type collectionViewProperty struct {
	Property string
	Width    int
	Wrap     *bool
}

type collectionQuery struct {
	bytes                  int
	Calculations           map[string]collectionAggregationResult
	CollectionGroupResults collectionResults      `json:"collection_group_results"`
	BoardColumns           collectionBoardColumns `json:"board_columns"`
	Groups                 collectionBoardColumns // groups of a table, list, or gallery, such as table_groups
	Results                map[string]collectionResults
}

type collectionResults struct {
	BlockIDs           []string                      `json:"blockIds"`
	AggregationResults []collectionAggregationResult `json:"aggregationResults"`
}

type collectionAggregationResult struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type collectionBoardColumns struct {
	Results []any `json:"results"`
}

type automation struct {
	Role       string               `json:"role"`
	ID         string               `json:"id"`
	ActionIDs  []string             `json:"action_ids"`
	Properties automationProperties `json:"properties"`
}

type automationProperties struct {
	Name string `json:"name"`
	Icon string `json:"icon"`
}

type automationAction struct {
	Role   string                 `json:"role"`
	ID     string                 `json:"id"`
	Type   string                 `json:"type"`
	Config automationActionConfig `json:"config"`
}

type automationActionConfig struct {
	Target automationActionTarget `json:"target"`
}

type automationActionTarget struct {
	Type   string `json:"type"`
	URL    string `json:"url"`
	PageID string `json:"pageId"`
}

// UnmarshalJSON decodes a view's reducer results. Older record maps carry the
// ungrouped rows as top-level blockIds/aggregationResults; those fill in only
// what collection_group_results leaves empty, so the outcome does not depend
// on key order when both forms are present.
func (q *collectionQuery) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*q = collectionQuery{bytes: len(data), Results: map[string]collectionResults{}}
	if value, ok := raw["collection_group_results"]; ok {
		if err := json.Unmarshal(value, &q.CollectionGroupResults); err != nil {
			return err
		}
	}
	if value, ok := raw["board_columns"]; ok {
		if err := json.Unmarshal(value, &q.BoardColumns); err != nil {
			return err
		}
	}
	if value, ok := raw["blockIds"]; ok && len(q.CollectionGroupResults.BlockIDs) == 0 {
		if err := json.Unmarshal(value, &q.CollectionGroupResults.BlockIDs); err != nil {
			return err
		}
	}
	if value, ok := raw["aggregationResults"]; ok && len(q.CollectionGroupResults.AggregationResults) == 0 {
		if err := json.Unmarshal(value, &q.CollectionGroupResults.AggregationResults); err != nil {
			return err
		}
	}
	// Many old keys can stand for one current key. Their rows are joined first
	// and made unique once, not once for every key.
	joined := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		if strings.HasPrefix(key, "aggregation:") {
			var reducer struct {
				Result collectionAggregationResult `json:"aggregationResult"`
			}
			if err := json.Unmarshal(raw[key], &reducer); err == nil {
				if q.Calculations == nil {
					q.Calculations = map[string]collectionAggregationResult{}
				}
				q.Calculations[key] = reducer.Result
			}
			continue
		}
		if !strings.HasPrefix(key, "results:") {
			if strings.HasSuffix(key, "_groups") {
				// Rows render without this list, so an unexpected shape is no error.
				_ = json.Unmarshal(raw[key], &q.Groups)
			}
			continue
		}
		var results collectionResults
		if err := json.Unmarshal(raw[key], &results); err != nil {
			return err
		}
		key = currentGroupResultKey(key)
		if merged, ok := q.Results[key]; ok {
			results.BlockIDs = append(merged.BlockIDs, results.BlockIDs...)
			joined[key] = true
		}
		q.Results[key] = results
	}
	for key := range joined {
		results := q.Results[key]
		results.BlockIDs = notionrecordmap.DedupeStrings(results.BlockIDs)
		q.Results[key] = results
	}
	return nil
}

// SubpageLink is a child page reachable from a page, identified by its
// normalized PageID and its display Title.
type SubpageLink struct {
	PageID string
	Title  string
}

type subpageLinkCandidate struct {
	PageID string
	Title  string
}

type mentionResolver func(kind string, value any, rawText string) string

// resolveLimit maps a configured RenderInput limit to an effective ceiling: 0
// selects def, a negative value disables the limit (returns 0, meaning "no
// limit"), and any positive value is used as-is.
func resolveLimit(configured, def int) int {
	switch {
	case configured == 0:
		return def
	case configured < 0:
		return 0
	default:
		return configured
	}
}

// RenderPage renders the page identified by input.PageID from input.RecordMap
// into a sanitized HTML fragment. It checks generated URLs and escapes
// author text, including any temporary addresses in that text. It
// returns an error if the record map cannot be parsed or the root page is not
// present. Malformed child blocks are skipped and counted in the warning banner.
//
// Database formulas use the stored expression tree. A formula supplied only
// as Formula 2.0 text cannot be evaluated. Rollups use at most 1,000 loaded
// relation targets and stay blank if any target is unavailable, evaluation
// recurses in a cycle, or the calculation exceeds the render work limits.
func RenderPage(input RenderInput) (rendered string, err error) {
	return RenderPageContext(context.Background(), input)
}

// RenderPageContext renders like RenderPage, checking ctx before and after JSON
// decoding and throughout traversal. Cancellation returns no partial HTML.
func RenderPageContext(ctx context.Context, input RenderInput) (rendered string, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	defer recoverRender(&err)
	rm, err := decodeRecordMap(input.RecordMap, input.UnsafeRenderNotionSignedURLs, resolveLimit(input.MaxRecordMapBytes, DefaultMaxRecordMapBytes))
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if limit := resolveLimit(input.MaxBlocks, DefaultMaxBlocks); limit > 0 && len(rm.Block) > limit {
		return "", fmt.Errorf("%w: %d > %d blocks", ErrTooManyBlocks, len(rm.Block), limit)
	}
	bad, err := rm.prepareBlocks(ctx, NormalizeID(input.PageID))
	if err != nil {
		return "", err
	}
	if bad > 0 {
		input.Warnings = append(slices.Clip(input.Warnings), RenderWarning{Kind: RenderWarningMalformedBlocks, Count: bad})
	}

	var b strings.Builder
	maxOutput := resolveLimit(input.MaxOutputBytes, DefaultMaxOutputBytes)
	rm.state = &renderState{
		ctx:       ctx,
		blocks:    blockRenderBudget(len(rm.Block)),
		out:       &b,
		maxOutput: maxOutput,
		work:      workBudget(len(input.RecordMap)),
	}
	rm.state.rows = collectionRowRenderBudget(rm)
	root, ok := rm.readBlock(NormalizeID(input.PageID))
	if !ok {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rm.state.overflow {
			return "", ErrOutputTooLarge
		}
		return "", fmt.Errorf("%w: %q", ErrPageNotFound, input.PageID)
	}
	if strings.TrimSpace(root.Type) == "" {
		return "", fmt.Errorf("notion root block %q has no type: use ingest.NormalizeRecordMap before rendering raw API records", input.PageID)
	}
	rm.scratch = &renderScratch{now: input.formulaTime(), linkTargets: pageLinkTargets(rm, input)}
	// Avoid repeatedly copying a long page as its HTML grows. Limit the
	// reservation even when a small view carries a large record map.
	reserve := min(len(input.RecordMap), 512<<10, len(rm.Block)*1024)
	if maxOutput > 0 {
		reserve = min(reserve, maxOutput)
	}
	b.Grow(reserve)
	b.WriteString(`<div class="`)
	b.WriteString(html.EscapeString(strings.Join(notionBodyClasses(root), " ")))
	b.WriteString(`">`)
	renderPageCover(&b, rm, root, input)
	renderPageIconHero(&b, rm, root, input)
	renderPageTitle(&b, rm, root, input)
	renderWarnings(&b, input.Warnings, input)
	if isDatabaseBlock(root.Type) {
		renderDatabasePage(&b, rm, root, input)
	}
	renderBlockList(&b, rm, root.Content, input, 0)
	b.WriteString(`</div>`)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if rm.state.overflow || (maxOutput > 0 && b.Len() > maxOutput) {
		return "", fmt.Errorf("%w: more than %d bytes", ErrOutputTooLarge, maxOutput)
	}
	return b.String(), nil
}

func (rm recordMap) prepareBlocks(ctx context.Context, root string) (int, error) {
	bad := 0
	for id, b := range rm.Block {
		if err := ctx.Err(); err != nil {
			return 0, err
		}

		if b.invalid && (id != root || b.Type == "") {
			delete(rm.Block, id)
			bad++
		}
	}
	return bad, ctx.Err()
}

// decodedRecordMapSizes is how many times its length a record map may take in
// memory once it is parsed. Record maps of Notion take about six times.
const decodedRecordMapSizes = 8

// parseRecordMap parses a record map of at most limit bytes, or of any size
// when limit is not positive. It first estimates the memory the parsed record
// map takes, because the length says little about it: 32 MiB of "{}," parse to
// more than a gigabyte.
func parseRecordMap(raw json.RawMessage, limit int) (recordMap, error) {
	return decodeRecordMap(raw, false, limit)
}

func decodeRecordMap(raw json.RawMessage, unsafeURLs bool, limit int) (recordMap, error) {
	var rm recordMap
	if len(raw) == 0 {
		return rm, ErrPageNotFound
	}
	if limit > 0 {
		if len(raw) > limit {
			return rm, fmt.Errorf("%w: %d > %d bytes", ErrRecordMapTooLarge, len(raw), limit)
		}
		size, ok := jsonsize.Estimate(raw)
		if !ok {
			return rm, fmt.Errorf("%w: it nests deeper than %d levels", ErrRecordMapTooLarge, jsonsize.MaxDepth)
		}
		if size > decodedRecordMapSizes*int64(limit) {
			return rm, fmt.Errorf("%w: it takes about %d MiB of memory, more than %d times the limit of %d bytes", ErrRecordMapTooLarge, size>>20, decodedRecordMapSizes, limit)
		}
	}
	err := jsonv2.Unmarshal(raw, &rm, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
	if err != nil {
		rm = recordMap{}
		err = json.Unmarshal(raw, &rm)
	}
	if !unsafeURLs {
		rm.SignedURLs = nil
	}
	rm.deniedBlocks = removeDenied(rm.Block, func(b block) string { return b.Role })
	rm.deniedSources = removeDenied(rm.Collection, func(c collection) string { return c.Role })
	views := removeDenied(rm.CollectionView, func(v collectionView) string { return v.Role })
	for id := range views {
		rm.CollectionView[id] = collectionView{Role: "none", ID: id}
	}
	if len(rm.deniedSources)+len(views) > 0 {
		for id, queries := range rm.CollectionQuery {
			if rm.deniedSources[NormalizeID(id)] {
				delete(rm.CollectionQuery, id)
			} else if len(views) > 0 {
				deleteAliases(queries, views)
			}
		}
	}
	removeDenied(rm.NotionUser, func(u notionUser) string { return u.Role })
	removeDenied(rm.Automation, func(b automation) string { return b.Role })
	removeDenied(rm.AutomationAction, func(a automationAction) string { return a.Role })
	return rm, err
}

func removeDenied[T any](records map[string]T, role func(T) string) map[string]bool {
	var denied map[string]bool
	for id, record := range records {
		if notionrecordmap.DeniedRole(role(record)) {
			if denied == nil {
				denied = map[string]bool{}
			}
			denied[NormalizeID(id)] = true
		}
	}
	if len(denied) > 0 {
		deleteAliases(records, denied)
	}
	return denied
}

func deleteAliases[T any](records map[string]T, denied map[string]bool) {
	maps.DeleteFunc(records, func(id string, _ T) bool { return denied[NormalizeID(id)] })
}

// recoverRender turns a panic into an error. The record map is not trusted,
// and one page that the renderer cannot handle must not end the process.
func recoverRender(err *error) {
	if recovered := recover(); recovered != nil {
		*err = fmt.Errorf("notion: rendering failed: %v", recovered)
	}
}

func renderWarnings(out *strings.Builder, warnings []RenderWarning, input RenderInput) {
	warnings = normalizeRenderWarnings(warnings)
	if len(warnings) == 0 {
		return
	}
	out.WriteString(`<div class="notion-render-warning" role="note"><span class="notion-render-warning__icon" aria-hidden="true">!</span><div class="notion-render-warning__body"><strong>`)
	out.WriteString(html.EscapeString(input.t("notion.render_warning_title", "Some Notion content could not be loaded.")))
	out.WriteString(`</strong><ul>`)
	for _, warning := range warnings {
		out.WriteString(`<li>`)
		out.WriteString(html.EscapeString(renderWarningText(warning, input)))
		out.WriteString(`</li>`)
	}
	out.WriteString(`</ul></div></div>`)
}

func normalizeRenderWarnings(warnings []RenderWarning) []RenderWarning {
	order := []string{
		RenderWarningMalformedBlocks,
		RenderWarningFetchErrors,
		RenderWarningAssetDownloadErrors,
		RenderWarningAssetsTruncated,
		RenderWarningBlocksTruncated,
		RenderWarningCollectionsTruncated,
	}
	totals := map[string]int{}
	for _, warning := range warnings {
		switch warning.Kind {
		case RenderWarningMalformedBlocks, RenderWarningFetchErrors, RenderWarningAssetDownloadErrors, RenderWarningAssetsTruncated, RenderWarningBlocksTruncated, RenderWarningCollectionsTruncated:
			count := warning.Count
			if count <= 0 {
				count = 1
			}
			totals[warning.Kind] += count
		}
	}
	out := make([]RenderWarning, 0, len(totals))
	for _, kind := range order {
		if count := totals[kind]; count > 0 {
			out = append(out, RenderWarning{Kind: kind, Count: count})
		}
	}
	return out
}

func renderWarningText(warning RenderWarning, loc RenderInput) string {
	counted := func(key, singular, plural string) string {
		if warning.Count <= 1 {
			return "1 " + loc.t(key, singular)
		}
		return fmt.Sprintf("%d %s", warning.Count, loc.t(key, plural))
	}
	switch warning.Kind {
	case RenderWarningMalformedBlocks:
		if warning.Count == 1 {
			return loc.t("notion.warn_malformed_block", "1 malformed block skipped")
		}
		return fmt.Sprintf("%d %s", warning.Count, loc.t("notion.warn_malformed_blocks", "malformed blocks skipped"))
	case RenderWarningFetchErrors:
		return counted("notion.warn_fetch", "fetch warning", "fetch warnings")
	case RenderWarningAssetDownloadErrors:
		return counted("notion.warn_asset_download", "asset download warning", "asset download warnings")
	case RenderWarningAssetsTruncated:
		return loc.t("notion.warn_assets_truncated", "Asset limit reached; some media may be unavailable.")
	case RenderWarningBlocksTruncated:
		return loc.t("notion.warn_blocks_truncated", "Block limit reached; some page content may be missing.")
	case RenderWarningCollectionsTruncated:
		return loc.t("notion.warn_collections_truncated", "Collection data is incomplete; some database content may be missing.")
	default:
		return "Notion render warning"
	}
}

func notionBodyClasses(root block) []string {
	classes := []string{"notion-body"}
	if boolValue(root.Format["page_full_width"]) {
		classes = append(classes, "notion-body--full-width")
	}
	if boolValue(root.Format["page_small_text"]) {
		classes = append(classes, "notion-body--small-text")
	}
	font := strings.ToLower(strings.TrimSpace(stringValue(root.Format["page_font"])))
	switch font {
	case "serif":
		classes = append(classes, "notion-body--font-serif")
	case "mono", "monospace", "code":
		classes = append(classes, "notion-body--font-mono")
	}
	return classes
}

// maxRenderDepth is the deepest block nesting level the renderer emits.
const maxRenderDepth = 32

func renderBlockList(out *strings.Builder, rm recordMap, ids []string, input RenderInput, depth int) {
	if depth > maxRenderDepth {
		return
	}
	for i := 0; i < len(ids); {
		// A list may name blocks that are not there, and name any block again.
		if !rm.charge(8 + len(ids[i])) {
			return
		}
		id := NormalizeID(ids[i])
		blk, ok := rm.Block[id]
		if !ok {
			i++
			continue
		}
		if isListBlock(blk.Type) {
			listType := blk.Type
			start := listStartIndex(blk)
			group := make([]string, 0, 4)
			for i < len(ids) {
				if !rm.charge(8 + len(ids[i])) {
					return
				}
				nextID := NormalizeID(ids[i])
				next, ok := rm.Block[nextID]
				if !ok {
					// A block that could not be loaded does not end the list.
					i++
					continue
				}
				if next.Type != listType {
					break
				}
				group = append(group, nextID)
				i++
			}
			renderList(out, rm, group, input, depth, listType, start)
			continue
		}
		renderBlock(out, rm, id, input, depth)
		i++
	}
}

func renderBlock(out *strings.Builder, rm recordMap, id string, input RenderInput, depth int) {
	if depth > maxRenderDepth {
		return
	}
	if !rm.spendRenderBudget() {
		return
	}
	blk, ok := rm.readBlock(id)
	if !ok {
		return
	}
	text := func() string {
		resolver := notionMentionResolver(rm, input)
		switch blk.Type {
		case "text", "header", "sub_header", "sub_sub_header", "header_4", "to_do", "quote", "callout", "toggle":
			return bodyRichText(blk.Properties["title"], resolver)
		}
		label := richTextWithResolver(blk.Properties["title"], resolver)
		switch blk.Type {
		case "button", "file", "pdf", "drive", "external_object_instance", "bookmark", "tweet", "embed", "gist", "figma", "typeform", "replit", "codepen", "excalidraw", "maps", "miro":
			return withoutLinks(label)
		}
		return label
	}
	if !isListBlock(blk.Type) {
		renderLinkTarget(out, rm, blk)
	}
	switch blk.Type {
	case "text":
		if renderTextBlock(out, rm, blk, input, depth, text()) {
			return
		}
	case "header", "sub_header", "sub_sub_header", "header_4":
		if renderHeadingBlock(out, rm, blk, input, depth, text()) {
			return
		}
	case "bulleted_list", "numbered_list":
		renderList(out, rm, []string{id}, input, depth, blk.Type, listStartIndex(blk))
	case "code":
		renderCode(out, rm, blk, input)
	case "equation":
		renderEquation(out, blk)
	case "table_of_contents":
		renderTableOfContents(out, rm, blk, input)
	case "column_list":
		renderColumnListBlock(out, rm, blk, input, depth)
	case "column":
		renderColumnBlock(out, rm, blk, input, depth)
	case "synced_block", "transclusion_container":
		renderSyncedBlock(out, rm, blk, input, depth)
	case "transclusion_reference":
		renderTransclusionReference(out, rm, blk, input, depth)
	case "button":
		renderButtonBlock(out, rm, blk, input, text())
	case "tab":
		renderTabBlock(out, rm, blk, input, depth)
	case "breadcrumb":
		renderBreadcrumbBlock(out, rm, input)
	case "to_do":
		if renderTodoBlock(out, rm, blk, input, depth, text()) {
			return
		}
	case "quote":
		renderQuoteBlock(out, rm, blk, input, depth, text())
	case "callout":
		renderCalloutBlock(out, rm, blk, input, depth, text())
	case "toggle":
		renderToggleBlock(out, rm, blk, input, depth, text())
	case "divider":
		out.WriteString(`<hr>`)
	case "image":
		renderImageBlock(out, rm, blk, input, text)
	case "video", "audio":
		renderPlayer(out, rm, blk, input, text())
	case "file", "pdf":
		renderFileBlock(out, rm, blk, input, text())
	case "bookmark":
		renderExternalLinkBlock(out, rm, blk, text(), input)
	case "tweet":
		renderTweetBlock(out, rm, blk, text(), input)
	case "drive":
		label := text()
		if !renderDriveCard(out, rm, blk, label, input) {
			renderEmbeddedOrExternalLinkBlock(out, rm, blk, label, input)
		}
	case "external_object_instance":
		label := text()
		if !renderExternalObjectBlock(out, rm, blk, label, input) {
			renderEmbeddedOrExternalLinkBlock(out, rm, blk, label, input)
		}
	case "embed", "gist", "figma", "typeform", "replit", "codepen", "excalidraw", "maps", "miro":
		renderEmbeddedOrExternalLinkBlock(out, rm, blk, text(), input)
	case "page", "alias":
		renderLinkedPageBlock(out, rm, blk, input)
	case "table":
		renderTable(out, rm, blk, input)
	case "collection_view", "collection_view_page":
		if blk.Type == "collection_view_page" && (input.LinkChildDatabases || blk.LinkOnly || notionPageHrefForInput(input, blk.ID) != "") {
			renderLinkedPageBlock(out, rm, blk, input)
			return
		}
		renderCollectionView(out, rm, blk, richTextWithResolver(blk.titleDecoration(), notionMentionResolver(rm, input)), input)
	default:
		renderDefaultBlock(out, rm, blk, input, text())
	}

	if !blockRendersOwnChildren(blk.Type) && !input.hideChildren(blk.Type) {
		renderChildren(out, rm, blk, input, depth)
	}
}

// renderTextBlock renders a "text" (paragraph) block. It reports whether it
// fully handled the block (including its children), in which case the caller
// must return without falling through to the shared child rendering.
func renderTextBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) bool {
	if text == "" && len(blk.Content) == 0 {
		out.WriteString(`<p class="notion-blank" aria-hidden="true">&nbsp;</p>`)
		return true
	}
	if len(blk.Content) > 0 {
		out.WriteString(`<div class="notion-block-with-children notion-block-with-children--text">`)
		out.WriteString(`<p dir="auto"`)
		out.WriteString(blockClassAttr(blk))
		out.WriteString(`>`)
		out.WriteString(text)
		out.WriteString(`</p>`)
		renderChildBlockGroup(out, rm, blk, input, depth)
		out.WriteString(`</div>`)
		return true
	}
	out.WriteString(`<p dir="auto"`)
	out.WriteString(blockClassAttr(blk))
	out.WriteString(`>`)
	out.WriteString(text)
	out.WriteString(`</p>`)
	return false
}

// renderHeadingBlock renders a heading block. It reports whether the block was
// rendered as a toggle heading, which handles its own children and means the
// caller must return without falling through to the shared child rendering.
func renderHeadingBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) bool {
	level := notionHeadingLevel(blk.Type)
	if renderToggleHeading(out, rm, blk, input, depth, level, text) {
		return true
	}
	renderHeading(out, rm, level, text, blk)
	return false
}

func renderColumnListBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	out.WriteString(`<div class="notion-column-list">`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</div>`)
}

func renderColumnBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	out.WriteString(`<div class="notion-column"`)
	if style := columnRatioStyle(blk); style != "" {
		out.WriteString(style)
	}
	out.WriteString(`>`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</div>`)
}

func renderSyncedBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	out.WriteString(`<div class="notion-synced-block">`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</div>`)
}

// renderTodoBlock renders a "to_do" block. It reports whether it fully handled
// the block (including its children), in which case the caller must return
// without falling through to the shared child rendering.
func renderTodoBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) bool {
	if len(blk.Content) > 0 {
		out.WriteString(`<div class="notion-block-with-children notion-block-with-children--todo">`)
		renderTodoLine(out, rm, blk, input, text)
		renderChildBlockGroup(out, rm, blk, input, depth)
		out.WriteString(`</div>`)
		return true
	}
	renderTodoLine(out, rm, blk, input, text)
	return false
}

func renderQuoteBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) {
	out.WriteString(`<blockquote dir="auto"`)
	if blk.Format["quote_size"] == "large" {
		out.WriteString(blockClassAttr(blk, "notion-quote--large"))
	} else {
		out.WriteString(blockClassAttr(blk))
	}
	out.WriteString(`>`)
	if len(blk.Content) > 0 {
		out.WriteString(`<p>`)
		out.WriteString(text)
		out.WriteString(`</p>`)
		renderChildBlockGroup(out, rm, blk, input, depth)
	} else {
		out.WriteString(text)
	}
	out.WriteString(`</blockquote>`)
}

func renderCalloutBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) {
	out.WriteString(`<div class="notion-callout`)
	if color := notionBlockColorClass(blk); color != "" {
		out.WriteString(` `)
		out.WriteString(html.EscapeString(color))
	}
	out.WriteString(`">`)
	if icon, _ := blk.Format["page_icon"].(string); icon != "" {
		var iconHTML strings.Builder
		if renderBlockIcon(&iconHTML, rm, blk, icon, input) {
			out.WriteString(`<span class="notion-callout__icon">`)
			out.WriteString(iconHTML.String())
			out.WriteString(`</span>`)
		}
	}
	out.WriteString(`<div class="notion-callout__content" dir="auto">`)
	if boolValue(blk.Format["toggleable"]) {
		renderToggleBlock(out, rm, blk, input, depth, text)
	} else {
		out.WriteString(text)
		renderChildren(out, rm, blk, input, depth)
	}
	out.WriteString(`</div></div>`)
}

func renderToggleBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) {
	out.WriteString(`<details`)
	out.WriteString(blockClassAttr(blk, "notion-toggle"))
	out.WriteString(">")
	renderSummaryStart(out, text, input)
	out.WriteString(text)
	out.WriteString(`</summary>`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</details>`)
}

func renderImageBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text func() string) {
	src := mediaAssetURL(input, rm, blk)
	if src == "" {
		src = safeExternalImageURL(blockSource(blk))
	}
	if src != "" {
		renderMediaFigureStart(out, blk, "image")
		alt := firstNonBlank(plainText(blk.Properties["alt_text"]), plainText(blk.Properties["caption"]), plainText(blk.Properties["title"]), fileLabel(uploadSource(blk)))
		if href := imageHyperlinkHref(blk, input); href != "" {
			renderHyperlinkedImage(out, "notion-media__link", src, alt, href)
		} else {
			renderLightboxImage(out, "notion-media__link", src, alt)
		}
		if caption := richTextWithResolver(blk.Properties["caption"], notionMentionResolver(rm, input)); caption != "" {
			out.WriteString(`<figcaption>`)
			out.WriteString(caption)
			out.WriteString(`</figcaption>`)
		}
		out.WriteString(`</figure>`)
	} else if source := uploadSource(blk); isNotionHostedURL(source) {
		renderFilePlaceholder(out, rm, blk, firstText(text(), fileLabel(source)), input)
	} else {
		renderExternalLinkBlock(out, rm, blk, text(), input)
	}
}

// mediaAssetURL returns the resolved URL of a media block's file.
func mediaAssetURL(input RenderInput, rm recordMap, blk block) string {
	return firstNonBlank(
		resolvedAssetSourceURL(input, rm, blk.ID, uploadSource(blk)),
		resolvedAssetSourceURL(input, rm, blk.ID, blockSource(blk)),
	)
}

// mediaUnavailable reports whether a media block without a resolved URL holds a
// file that only Notion can serve.
func mediaUnavailable(blk block) bool {
	return isNotionAssetURL(firstNonBlank(blockSource(blk), uploadSource(blk)))
}

// mediaLabel gives a player an accessible name, mirroring how images always
// carry alt text; figcaption alone does not name it.
func mediaLabel(blk block) string {
	return firstNonBlank(plainText(blk.Properties["caption"]), fileLabel(uploadSource(blk)), plainText(blk.Properties["title"]))
}

func renderPlayer(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	src := mediaAssetURL(input, rm, blk)
	external := src == ""
	if external {
		src = externalPlayerURL(blk)
	}
	label := firstText(text, fileLabel(uploadSource(blk)))
	if src == "" {
		switch {
		case mediaUnavailable(blk):
			renderFilePlaceholder(out, rm, blk, label, input)
		case blk.Type == "video":
			renderEmbeddedOrExternalLinkBlock(out, rm, blk, text, input)
		default:
			renderExternalLinkBlock(out, rm, blk, text, input)
		}
		return
	}
	renderMediaFigureStart(out, blk, blk.Type)
	out.WriteString("<" + blk.Type + ` controls preload="metadata"`)
	out.WriteString(attr("src", src))
	out.WriteString(attr("aria-label", mediaLabel(blk)))
	out.WriteString("></" + blk.Type + ">")
	if external {
		renderEmbedFigcaption(out, rm, blk, src, withoutLinks(label), input)
	} else {
		renderCaptionOrLabel(out, rm, blk, input, label)
	}
	out.WriteString("</figure>")
}

func renderFileBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	fileName := fileLabel(uploadSource(blk))
	linkLabel := firstText(text, firstNonBlank(fileName, input.t("notion.download_file", "Download file")))
	if src := mediaAssetURL(input, rm, blk); src != "" {
		if isLocalPDFURL(src) {
			renderPDFEmbed(out, rm, blk, src, firstText(text, firstNonBlank(fileName, pdfFilename(src))), input)
		} else {
			renderFileLink(out, rm, blk, src, linkLabel, input)
		}
	} else if mediaUnavailable(blk) {
		renderFilePlaceholder(out, rm, blk, firstText(text, fileName), input)
	} else if src := input.publicLink(blockSource(blk)); src != "" {
		renderFileLink(out, rm, blk, src, linkLabel, input)
	}
}

func renderDefaultBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	if blockSource(blk) != "" {
		renderExternalLinkBlock(out, rm, blk, text, input)
	} else if text != "" {
		out.WriteString(`<p dir="auto"` + blockClassAttr(blk) + ">")
		out.WriteString(text)
		out.WriteString(`</p>`)
	}
}

// renderTodoLine emits the checkbox and text of a to-do. The checkbox takes its
// accessible name from the text span; an empty to-do gets a generic label.
func renderTodoLine(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	checked := todoChecked(blk)
	labelID := rm.uniqueElementID("notion-todo-" + elementIDToken(blk.ID))
	out.WriteString(`<p dir="auto"`)
	if checked {
		out.WriteString(blockClassAttr(blk, "notion-todo", "notion-todo--checked"))
	} else {
		out.WriteString(blockClassAttr(blk, "notion-todo"))
	}
	out.WriteString(`>`)
	out.WriteString(`<input type="checkbox" disabled`)
	if checked {
		out.WriteString(` checked`)
	}
	if strings.TrimSpace(plainText(blk.Properties["title"])) != "" {
		out.WriteString(attr("aria-labelledby", labelID))
	} else {
		out.WriteString(attr("aria-label", input.t("notion.todo", "To-do")))
	}
	out.WriteString(`> `)
	out.WriteString(`<span class="notion-todo__text"`)
	out.WriteString(attr("id", labelID))
	out.WriteString(`>`)
	out.WriteString(text)
	out.WriteString(`</span>`)
	out.WriteString(`</p>`)
}

// pageLinkTargets returns the anchors that links on the page point to. A block
// other than a heading gets an element ID only when something links to it.
func pageLinkTargets(rm recordMap, input RenderInput) map[string]bool {
	pageID := NormalizeID(input.PageID)
	targets := map[string]bool{}
	for _, id := range input.AnchorBlockIDs {
		if !rm.charge(len(id) + 8) {
			return nil
		}
		if normalized, ok := normalizedPageID(id); ok {
			targets[headingAnchor(normalized)] = true
		}
	}
	for _, blk := range rm.Block {
		if !rm.charge(blk.bytes) {
			return nil
		}
		for _, property := range blk.Properties {
			if !rm.withinOutput() {
				return nil
			}
			parts, _ := property.([]any)
			for _, rawPart := range parts {
				if !rm.withinOutput() {
					return nil
				}
				part, _ := rawPart.([]any)
				link := richTextLinkDecoration(part)
				if !strings.Contains(link, "#") {
					continue
				}
				if linked, ok := notionPageIDFromLink(link); ok && linked != pageID {
					continue
				}
				if anchor := notionLinkFragmentAnchor(link); anchor != "" {
					targets[anchor] = true
				}
			}
		}
	}
	return targets
}

// renderLinkTarget writes the anchor of a block that a link on the page points
// to, once. Headings carry their own, and a column list lays out every child.
func renderLinkTarget(out *strings.Builder, rm recordMap, blk block) {
	if rm.scratch == nil || len(rm.scratch.linkTargets) == 0 || blk.Type == "column" || notionIsHeading(blk.Type) {
		return
	}
	anchor := headingAnchor(blk.ID)
	if !rm.scratch.linkTargets[anchor] {
		return
	}
	rm.scratch.linkTargets[anchor] = false
	out.WriteString(`<span class="notion-anchor"`)
	out.WriteString(attr("id", anchor))
	out.WriteString(`></span>`)
}

func renderChildren(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	renderBlockList(out, rm, blk.Content, input, depth+1)
}

func renderChildBlockGroup(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	if len(blk.Content) == 0 {
		return
	}
	out.WriteString(`<div class="notion-block-children">`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</div>`)
}

func isListBlock(blockType string) bool {
	return blockType == "bulleted_list" || blockType == "numbered_list"
}

func renderList(out *strings.Builder, rm recordMap, ids []string, input RenderInput, depth int, listType string, start int) {
	if len(ids) == 0 {
		return
	}
	tag := "ul"
	if listType == "numbered_list" {
		tag = "ol"
	}
	out.WriteString(`<`)
	out.WriteString(tag)
	if tag == "ol" && start > 1 {
		out.WriteString(` start="`)
		out.WriteString(fmt.Sprint(start))
		out.WriteString(`"`)
	}
	out.WriteString(`>`)
	for _, id := range ids {
		blk, ok := rm.readBlock(id)
		if !ok {
			continue
		}
		if !rm.spendRenderBudget() {
			break
		}
		out.WriteString(`<li dir="auto"`)
		out.WriteString(blockClassAttr(blk))
		out.WriteString(`>`)
		renderLinkTarget(out, rm, blk)
		out.WriteString(bodyRichText(blk.Properties["title"], notionMentionResolver(rm, input)))
		renderChildren(out, rm, blk, input, depth)
		out.WriteString(`</li>`)
	}
	out.WriteString(`</`)
	out.WriteString(tag)
	out.WriteString(`>`)
}

func listStartIndex(blk block) int {
	return max(1, intValue(blk.Format["list_start_index"]))
}

func (input RenderInput) hideChildren(kind string) bool {
	return input.HideTemplateAndTranscriptChildren && (kind == "factory" || kind == "transcription")
}

func blockRendersOwnChildren(blockType string) bool {
	switch blockType {
	case "text", "to_do", "quote", "callout", "toggle", "table", "page", "alias", "bulleted_list", "numbered_list", "column_list", "column", "synced_block", "transclusion_container", "transclusion_reference", "table_of_contents", "collection_view", "collection_view_page", "tab", "breadcrumb":
		return true
	default:
		return false
	}
}
