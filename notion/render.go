package notion

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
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
	RecordMap json.RawMessage   // normalized Notion record map containing the page and its blocks
	PageID    string            // ID of the page within RecordMap to render as root
	PagePaths map[string]string // page ID -> URL path, used to link subpages and mentions
	PageURLs  map[string]string // page ID -> explicit caller-owned URL; takes precedence over PagePaths
	AssetURLs map[string]string // asset key -> resolved URL for images, files, and media
	Warnings  []RenderWarning   // advisories rendered as a banner ahead of the content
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
//	               notion.todo, notion.toggle_details, notion.tweet,
//	               notion.untitled
//	Databases:     notion.checked, notion.database_view,
//	               notion.database_views, notion.no, notion.no_date,
//	               notion.no_status, notion.no_value, notion.other,
//	               notion.result, notion.unchecked, notion.yes
//	View names:    notion.view, notion.view_board, notion.view_calendar,
//	               notion.view_gallery, notion.view_list, notion.view_table,
//	               notion.view_timeline
//	Calculations:  notion.calc_average, notion.calc_checked, notion.calc_count,
//	               notion.calc_count_values, notion.calc_earliest,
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
//	               notion.warn_blocks_truncated,
//	               notion.warn_collections_truncated
//
// The date keys ask for a time.Time.Format layout, such as "2006-01-02". A
// layout that leaves out part of the date or time is ignored.
//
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
	if s.overflow {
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
	if rm.state.overflow {
		return false
	}
	rm.state.work -= n
	if rm.state.work < 0 || (rm.state.maxOutput > 0 && n > rm.state.maxOutput/4) {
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
func propertiesWork(properties map[string]any) int {
	work := 0
	for _, value := range properties {
		work += textWork(value)
	}
	return work
}

// renderScratch caches work within one RenderPage call. It is dropped with
// the render, so page data cannot pin memory across renders.
type renderScratch struct {
	formulaRegexps map[string]formulaPattern
	formulaWork    int
	coverSearch    int // blocks looked at in search of card covers
	elementIDs     map[string]int
	linkTargets    map[string]bool // anchors that links on the page point to; false once written
	dates          *dateLayouts
	location       *time.Location // zone of created, edited, and current times in formulas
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
func queryRowCount(query collectionQuery) int {
	rows := len(query.CollectionGroupResults.BlockIDs)
	for _, results := range query.Results {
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
		for _, query := range byView {
			rows += queryRowCount(query)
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

type block struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	CollectionID   string         `json:"collection_id"`
	ViewIDs        []string       `json:"view_ids"`
	ParentID       string         `json:"parent_id"`
	Properties     map[string]any `json:"properties"`
	Content        []string       `json:"content"`
	Format         map[string]any `json:"format"`
	CreatedTime    any            `json:"created_time"`
	LastEditedTime any            `json:"last_edited_time"`
}

type collection struct {
	ID     string                        `json:"id"`
	Name   any                           `json:"name"`
	Schema map[string]collectionProperty `json:"schema"`
}

type collectionProperty struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	NumberFormat string `json:"number_format"`
	ResultType   string `json:"result_type"`
	Prefix       string `json:"prefix"` // unique_id prefix ("TASK" renders as TASK-12)
	Formula      map[string]any
	OptionColors map[string]string
	OptionValues map[string]bool
}

func (p *collectionProperty) UnmarshalJSON(data []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.Name = stringValue(raw["name"])
	p.Type = stringValue(raw["type"])
	p.NumberFormat = firstNonBlank(stringValue(raw["number_format"]), stringValue(raw["format"]))
	p.ResultType = firstNonBlank(stringValue(raw["result_type"]), stringValue(raw["value_type"]))
	p.Prefix = stringValue(raw["prefix"])
	if child, ok := raw["unique_id"].(map[string]any); ok {
		p.Prefix = firstNonBlank(p.Prefix, stringValue(child["prefix"]))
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
	ID   string `json:"id"`
	Name string `json:"name"`
}

type collectionView struct {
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
	Results []collectionBoardColumn `json:"results"`
}

type collectionBoardColumn struct {
	Value   map[string]any `json:"value"`
	Hidden  bool           `json:"hidden"`
	Visible *bool          `json:"visible"`
}

type automation struct {
	ID         string               `json:"id"`
	ActionIDs  []string             `json:"action_ids"`
	Properties automationProperties `json:"properties"`
}

type automationProperties struct {
	Name string `json:"name"`
	Icon string `json:"icon"`
}

type automationAction struct {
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
	*q = collectionQuery{Results: map[string]collectionResults{}}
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
// into a single self-contained, sanitized HTML string. Untrusted text is
// escaped and only URLs that pass the package's safety checks are emitted. It
// returns an error if the record map cannot be parsed or the root page is not
// present.
func RenderPage(input RenderInput) (rendered string, err error) {
	defer recoverRender(&err)
	rm, err := parseRecordMap(input.RecordMap, resolveLimit(input.MaxRecordMapBytes, DefaultMaxRecordMapBytes))
	if err != nil {
		return "", err
	}
	if limit := resolveLimit(input.MaxBlocks, DefaultMaxBlocks); limit > 0 && len(rm.Block) > limit {
		return "", fmt.Errorf("%w: %d > %d blocks", ErrTooManyBlocks, len(rm.Block), limit)
	}
	rootID := NormalizeID(input.PageID)
	root, ok := rm.Block[rootID]
	if !ok {
		return "", fmt.Errorf("notion root page %q not found", input.PageID)
	}

	var b strings.Builder
	maxOutput := resolveLimit(input.MaxOutputBytes, DefaultMaxOutputBytes)
	rm.state = &renderState{
		blocks:    blockRenderBudget(len(rm.Block)),
		rows:      collectionRowRenderBudget(rm),
		out:       &b,
		maxOutput: maxOutput,
		work:      workBudget(len(input.RecordMap)),
	}
	rm.scratch = &renderScratch{location: input.Location, linkTargets: pageLinkTargets(rm, input)}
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
	if rm.state.overflow || (maxOutput > 0 && b.Len() > maxOutput) {
		return "", fmt.Errorf("%w: more than %d bytes", ErrOutputTooLarge, maxOutput)
	}
	return b.String(), nil
}

// decodedRecordMapSizes is how many times its length a record map may take in
// memory once it is parsed. Record maps of Notion take about six times.
const decodedRecordMapSizes = 8

// parseRecordMap parses a record map of at most limit bytes, or of any size
// when limit is not positive. It first estimates the memory the parsed record
// map takes, because the length says little about it: 32 MiB of "{}," parse to
// more than a gigabyte.
func parseRecordMap(raw json.RawMessage, limit int) (recordMap, error) {
	var rm recordMap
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
	err := json.Unmarshal(raw, &rm)
	return rm, err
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
		RenderWarningFetchErrors,
		RenderWarningAssetDownloadErrors,
		RenderWarningAssetsTruncated,
		RenderWarningBlocksTruncated,
		RenderWarningCollectionsTruncated,
	}
	totals := map[string]int{}
	for _, warning := range warnings {
		switch warning.Kind {
		case RenderWarningFetchErrors, RenderWarningAssetDownloadErrors, RenderWarningAssetsTruncated, RenderWarningBlocksTruncated, RenderWarningCollectionsTruncated:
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
	switch warning.Kind {
	case RenderWarningFetchErrors:
		return fmt.Sprintf("%d %s", max(warning.Count, 1), loc.t("notion.warn_fetch", "fetch warnings"))
	case RenderWarningAssetDownloadErrors:
		return fmt.Sprintf("%d %s", max(warning.Count, 1), loc.t("notion.warn_asset_download", "asset download warnings"))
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
		if !rm.spendWork(8) {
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
	blk, ok := rm.Block[id]
	if !ok || !rm.spendWork(propertiesWork(blk.Properties)) {
		return
	}
	text := func() string {
		return richTextWithResolver(blk.Properties["title"], notionMentionResolver(rm, input))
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
		renderTableOfContents(out, rm, input)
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
	case "video":
		renderVideoBlock(out, rm, blk, input, text())
	case "audio":
		renderAudioBlock(out, rm, blk, input, text())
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
		renderCollectionView(out, rm, blk, richTextWithResolver(blk.titleDecoration(), notionMentionResolver(rm, input)), input)
	default:
		renderDefaultBlock(out, rm, blk, input, text())
	}

	if !blockRendersOwnChildren(blk.Type) {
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
		out.WriteString(`<p`)
		out.WriteString(blockClassAttr(blk))
		out.WriteString(`>`)
		out.WriteString(text)
		out.WriteString(`</p>`)
		renderChildBlockGroup(out, rm, blk, input, depth)
		out.WriteString(`</div>`)
		return true
	}
	out.WriteString(`<p`)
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
	renderHeading(out, rm, level, text, blk, input)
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
	out.WriteString(`<blockquote`)
	out.WriteString(blockClassAttr(blk))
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
		if renderIconValue(&iconHTML, icon, resolvedAssetURL(input, rm, blk.ID, "icon", icon)) {
			out.WriteString(`<span class="notion-callout__icon">`)
			out.WriteString(iconHTML.String())
			out.WriteString(`</span>`)
		}
	}
	out.WriteString(`<div class="notion-callout__content">`)
	out.WriteString(text)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</div></div>`)
}

func renderToggleBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, text string) {
	out.WriteString(`<details`)
	out.WriteString(blockClassAttr(blk, "notion-toggle"))
	out.WriteString(`><summary>`)
	out.WriteString(firstText(text, input.t("notion.toggle_details", "Details")))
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

func renderVideoBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	fileName := fileLabel(uploadSource(blk))
	if src := mediaAssetURL(input, rm, blk); src != "" {
		renderMediaFigureStart(out, blk, "video")
		out.WriteString(`<video controls preload="metadata"`)
		out.WriteString(attr("src", src))
		out.WriteString(attr("aria-label", mediaLabel(blk)))
		out.WriteString(`></video>`)
		renderCaptionOrLabel(out, rm, blk, input, firstText(text, fileName))
		out.WriteString(`</figure>`)
	} else if mediaUnavailable(blk) {
		renderFilePlaceholder(out, rm, blk, firstText(text, fileName), input)
	} else {
		renderEmbeddedOrExternalLinkBlock(out, rm, blk, text, input)
	}
}

func renderAudioBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	fileName := fileLabel(uploadSource(blk))
	if src := mediaAssetURL(input, rm, blk); src != "" {
		renderMediaFigureStart(out, blk, "audio")
		out.WriteString(`<audio controls preload="metadata"`)
		out.WriteString(attr("src", src))
		out.WriteString(attr("aria-label", mediaLabel(blk)))
		out.WriteString(`></audio>`)
		renderCaptionOrLabel(out, rm, blk, input, firstText(text, fileName))
		out.WriteString(`</figure>`)
	} else if mediaUnavailable(blk) {
		renderFilePlaceholder(out, rm, blk, firstText(text, fileName), input)
	} else {
		renderExternalLinkBlock(out, rm, blk, text, input)
	}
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
	} else if src := blockSource(blk); src != "" {
		renderFileLink(out, rm, blk, src, linkLabel, input)
	}
}

func renderDefaultBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	if blockSource(blk) != "" {
		renderExternalLinkBlock(out, rm, blk, text, input)
	} else if text != "" {
		out.WriteString(`<p>`)
		out.WriteString(text)
		out.WriteString(`</p>`)
	}
}

// renderTodoLine emits the checkbox and text of a to-do. The checkbox takes its
// accessible name from the text span; an empty to-do gets a generic label.
func renderTodoLine(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	checked := todoChecked(blk)
	labelID := rm.uniqueElementID("notion-todo-" + elementIDToken(blk.ID))
	out.WriteString(`<p`)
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
	for _, blk := range rm.Block {
		for _, property := range blk.Properties {
			parts, _ := property.([]any)
			for _, rawPart := range parts {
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
		blk, ok := rm.Block[id]
		if !ok {
			continue
		}
		if !rm.spendRenderBudget() {
			break
		}
		out.WriteString(`<li`)
		out.WriteString(blockClassAttr(blk))
		out.WriteString(`>`)
		renderLinkTarget(out, rm, blk)
		out.WriteString(richTextWithResolver(blk.Properties["title"], notionMentionResolver(rm, input)))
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

func blockRendersOwnChildren(blockType string) bool {
	switch blockType {
	case "text", "to_do", "quote", "callout", "toggle", "table", "page", "alias", "bulleted_list", "numbered_list", "column_list", "column", "synced_block", "transclusion_container", "transclusion_reference", "table_of_contents", "collection_view", "collection_view_page", "tab", "breadcrumb":
		return true
	default:
		return false
	}
}
