package notion

import (
	"html"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func isDatabaseBlock(blockType string) bool {
	return blockType == "collection_view" || blockType == "collection_view_page"
}

func hidesCollectionName(format map[string]any) bool {
	return boolValue(format["hide_inline_collection_name"]) || boolValue(format["hide_linked_collection_name"])
}

// blockCollectionID returns the ID of the collection a database block shows.
func blockCollectionID(rm recordMap, blk block) string {
	if id := firstNonBlank(blk.CollectionID, pointerID(blk.Format["collection_pointer"])); id != "" {
		return id
	}
	for _, viewID := range blk.ViewIDs {
		if id := pointerID(rm.CollectionView[NormalizeID(viewID)].Format["collection_pointer"]); id != "" {
			return id
		}
	}
	return ""
}

// renderDatabasePage renders the views of a root block that is itself a
// database. The page title already shows the database name.
func renderDatabasePage(out *strings.Builder, rm recordMap, root block, input RenderInput) {
	format := maps.Clone(root.Format)
	if format == nil {
		format = map[string]any{}
	}
	format["hide_inline_collection_name"] = true
	root.Format = format
	renderCollectionView(out, rm, root, "", input)
}

func renderCollectionView(out *strings.Builder, rm recordMap, blk block, text string, input RenderInput) {
	collectionID := blockCollectionID(rm, blk)
	if collectionID == "" {
		for _, id := range blk.ViewIDs {
			if rm.CollectionView[NormalizeID(id)].Role == "none" {
				text = escapeText(input.t("notion.database_private", "This database is not public"))
				break
			}
		}
		renderCollectionPlaceholder(out, text, input)
		return
	}
	if !rm.spendRows(collectionBlockRowCount(rm, collectionID, blk.ViewIDs)) {
		return
	}
	coll := rm.Collection[collectionID]
	views := collectionRenderableViews(rm, collectionID, blk.ViewIDs)
	if len(coll.Schema) == 0 && !slices.ContainsFunc(views, func(v collectionRenderableView) bool { return len(v.Collection.Schema) > 0 }) {
		renderCollectionPlaceholder(out, escapeText(input.t("notion.database_private", "This database is not public")), input)
		return
	}
	title := ""
	if !hidesCollectionName(blk.Format) {
		if !rm.spendWork(textWork(coll.Name)) {
			return
		}
		title = firstNonBlank(richText(coll.Name), text)
		if icon, _ := coll.Icon.(string); title != "" && icon != "" {
			title = pageIconHTML(rm, collectionIconBlock(blk, icon), input) + title
		}
	}
	if len(views) == 0 {
		renderCollectionPlaceholder(out, title, input)
		return
	}
	sourceClass := collectionViewSourceClass(blk.Type)
	if len(views) == 1 {
		view := views[0]
		renderCollectionViewSection(out, rm, view, title, sourceClass, input)
		return
	}
	out.WriteString(`<section class="notion-collection notion-collection--views`)
	out.WriteString(sourceClass)
	out.WriteString(`">`)
	renderCollectionViewTabs(out, rm, blk, views, title, input)
	out.WriteString(`</section>`)
}

func collectionViewSourceClass(blockType string) string {
	if blockType == "collection_view_page" {
		return " notion-collection--view-page"
	}
	return ""
}

func (v collectionView) sourceID(fallback string) string {
	return firstNonBlank(pointerID(v.Format["collection_pointer"]), fallback)
}

type collectionRenderableView struct {
	Collection collection
	ID         string
	View       collectionView
	Query      collectionQuery
	RowIDs     []string
}

// collectionBlockRowCount is the number of rows the views of one collection
// block list, counting each distinct view once.
func collectionBlockRowCount(rm recordMap, collectionID string, viewIDs []string) int {
	rows := 0
	seen := map[string]struct{}{}
	for _, rawID := range viewIDs {
		if !rm.withinOutput() {
			break
		}
		viewID := NormalizeID(rawID)
		if _, ok := seen[viewID]; ok || viewID == "" {
			continue
		}
		seen[viewID] = struct{}{}
		source := rm.CollectionView[viewID].sourceID(collectionID)
		rows += rm.queryRowCount(rm.CollectionQuery[source][viewID])
	}
	return rows
}

func collectionRenderableViews(rm recordMap, collectionID string, viewIDs []string) []collectionRenderableView {
	out := make([]collectionRenderableView, 0, len(viewIDs))
	seen := map[string]struct{}{}
	for _, rawID := range viewIDs {
		if !rm.withinOutput() {
			break
		}
		viewID := NormalizeID(rawID)
		if viewID == "" {
			continue
		}
		if _, ok := seen[viewID]; ok {
			continue
		}
		seen[viewID] = struct{}{}
		view := rm.CollectionView[viewID]
		source := view.sourceID(collectionID)
		if rm.deniedSources[source] {
			view = collectionView{ID: viewID, Role: "none"}
		}
		coll := rm.Collection[source]
		query := rm.CollectionQuery[source][viewID]
		if !rm.charge(view.bytes+query.bytes+coll.bytes) || !rm.spendWork(textWork(view.Name)+len(view.Type)) {
			break
		}
		if view.ID == "" && view.Type == "" {
			continue
		}
		if view.Role == "none" || len(coll.Schema) == 0 {
			query = collectionQuery{}
		}
		out = append(out, collectionRenderableView{
			Collection: coll,
			ID:         viewID,
			View:       view,
			Query:      query,
			RowIDs:     collectionRowIDs(query),
		})
	}
	return out
}

func renderCollectionViewSection(out *strings.Builder, rm recordMap, view collectionRenderableView, title, sourceClass string, input RenderInput) {
	viewType := sanitizeClassToken(firstNonBlank(view.View.Type, "list"))
	out.WriteString(`<section class="notion-collection notion-collection--`)
	out.WriteString(html.EscapeString(viewType))
	out.WriteString(sourceClass)
	out.WriteString(collectionCardClasses(view.View))
	out.WriteString(`">`)
	if hidesCollectionName(view.View.Format) {
		title = ""
	}
	renderCollectionHead(out, title)
	renderCollectionViewBody(out, rm, view.Collection, view.View, view.Query, view.RowIDs, input)
	renderCollectionAggregations(out, rm, view.View, view.Collection, view.Query, input)
	out.WriteString(`</section>`)
}

func renderCollectionHead(out *strings.Builder, title string) {
	if title == "" {
		return
	}
	out.WriteString(`<div class="notion-collection__head"><strong>`)
	out.WriteString(title)
	out.WriteString(`</strong></div>`)
}

func renderCollectionViewTabs(out *strings.Builder, rm recordMap, blk block, views []collectionRenderableView, title string, input RenderInput) {
	base := strings.ReplaceAll(NormalizeID(blk.ID), "-", "")
	if base == "" {
		base = "collection"
	}
	base = rm.uniqueElementID("notion-collection-view-" + base)
	out.WriteString(`<div class="notion-tab-block notion-collection-view-tabs" data-notion-tabs>`)
	out.WriteString(`<div class="notion-tab-list" role="tablist" aria-label="`)
	out.WriteString(html.EscapeString(input.t("notion.database_views", "Database views")))
	out.WriteString(`">`)
	for i, view := range views {
		if !rm.withinOutput() {
			return
		}
		buttonID, panelID := notionTabIDs(base, i)
		className := "notion-tab-button"
		selected := "false"
		tabIndex := "-1"
		if i == 0 {
			className += " notion-tab-button--active"
			selected = "true"
			tabIndex = "0"
		}
		out.WriteString(`<button type="button" class="`)
		out.WriteString(className)
		out.WriteString(`" role="tab" id="`)
		out.WriteString(html.EscapeString(buttonID))
		out.WriteString(`" aria-selected="`)
		out.WriteString(selected)
		out.WriteString(`" aria-controls="`)
		out.WriteString(html.EscapeString(panelID))
		out.WriteString(`" tabindex="`)
		out.WriteString(tabIndex)
		out.WriteString(`" data-notion-tab-target="`)
		out.WriteString(html.EscapeString(panelID))
		out.WriteString(`">`)
		out.WriteString(`<span class="notion-tab-button__icon notion-tab-button__icon--`)
		out.WriteString(html.EscapeString(sanitizeClassToken(firstNonBlank(view.View.Type, "view"))))
		out.WriteString(`" aria-hidden="true"></span><span class="notion-tab-button__label">`)
		out.WriteString(html.EscapeString(collectionViewLabel(view.View, i, input)))
		out.WriteString(`</span></button>`)
	}
	out.WriteString(`</div>`)
	sharedTitle := true
	for _, view := range views {
		if hidesCollectionName(view.View.Format) {
			sharedTitle = false
		}
	}
	if sharedTitle {
		renderCollectionHead(out, title)
	}
	for i, view := range views {
		if !rm.withinOutput() {
			return
		}
		buttonID, panelID := notionTabIDs(base, i)
		viewType := sanitizeClassToken(firstNonBlank(view.View.Type, "list"))
		out.WriteString(`<section class="notion-tab-panel notion-collection-view-panel notion-collection-view-panel--`)
		out.WriteString(html.EscapeString(viewType))
		out.WriteString(collectionCardClasses(view.View))
		out.WriteString(`" role="tabpanel" tabindex="0" id="`)
		out.WriteString(html.EscapeString(panelID))
		out.WriteString(`" aria-labelledby="`)
		out.WriteString(html.EscapeString(buttonID))
		out.WriteString(`" data-notion-tab-panel>`)
		if !sharedTitle && !hidesCollectionName(view.View.Format) {
			renderCollectionHead(out, title)
		}
		renderCollectionViewBody(out, rm, view.Collection, view.View, view.Query, view.RowIDs, input)
		renderCollectionAggregations(out, rm, view.View, view.Collection, view.Query, input)
		out.WriteString(`</section>`)
	}
	out.WriteString(`</div>`)
}

func collectionViewLabel(view collectionView, index int, input RenderInput) string {
	if label := strings.TrimSpace(plainText(view.Name)); label != "" {
		return label
	}
	switch strings.ToLower(strings.TrimSpace(view.Type)) {
	case "table":
		return input.t("notion.view_table", "Table")
	case "list":
		return input.t("notion.view_list", "List")
	case "gallery":
		return input.t("notion.view_gallery", "Gallery")
	case "board":
		return input.t("notion.view_board", "Board")
	case "calendar":
		return input.t("notion.view_calendar", "Calendar")
	case "timeline":
		return input.t("notion.view_timeline", "Timeline")
	default:
		return input.t("notion.view", "View") + " " + strconv.Itoa(index+1)
	}
}

func renderCollectionViewBody(out *strings.Builder, rm recordMap, coll collection, view collectionView, query collectionQuery, rowIDs []string, input RenderInput) {
	if view.Role == "none" || len(coll.Schema) == 0 {
		renderCollectionPlaceholder(out, escapeText(input.t("notion.database_private", "This database is not public")), input)
		return
	}
	switch view.Type {
	case "table", "list", "board", "gallery", "calendar", "timeline", "":
	case "chart":
		renderCollectionPlaceholder(out, escapeText(input.t("notion.chart_unsupported", "Chart views are not supported")), input)
		return
	default:
		renderCollectionPlaceholder(out, escapeText(input.t("notion.view_unsupported", "This view is not supported")), input)
		return
	}
	listed := notionrecordmap.ListedGroups(view.Type, view.Format)
	reported := query.Groups.Results
	if view.Type == "board" {
		reported = query.BoardColumns.Results
	}
	if len(rowIDs) == 0 {
		if missingGroupRows(query, listed, reported) {
			renderCollectionPlaceholder(out, escapeText(renderWarningText(RenderWarning{Kind: RenderWarningCollectionsTruncated}, input)), input)
			return
		}
		defer renderCollectionPlaceholder(out, escapeText(input.t("notion.no_rows", "No rows")), input)
		if view.Type != "table" && view.Type != "board" && view.Type != "list" {
			return
		}
	}
	groupsForView := func() []collectionGroup {
		property := collectionGroupProperty(view)
		board := view.Type == "board"
		if len(query.Results) == 0 && (board || property == "") {
			return nil
		}
		specs := collectionGroupSpecs(listed, reported, property, board)
		var groups []collectionGroup
		if len(query.Results) > 0 {
			groups = collectionGroups(query, specs, input)
			hidden := notionrecordmap.HiddenGroups(listed, reported)
			for i := range groups {
				groups[i].Hidden = hidden[groups[i].Key]
			}
		} else {
			groups = collectionGroupsFromView(rm, coll, property, specs, rowIDs)
		}
		settings, _ := view.Format["collection_group_by"].(map[string]any)
		if !board && (boolValue(settings["hideEmptyGroups"]) || view.Type != "table" && view.Type != "list") {
			groups = slices.DeleteFunc(groups, func(g collectionGroup) bool { return len(g.RowIDs) == 0 })
		}
		for i := range groups {
			groups[i].PropertyName = coll.Schema[property].Name
		}
		return groups
	}
	if view.Type == "table" {
		properties := visibleCollectionPropertySpecs(view, coll)
		properties = slices.DeleteFunc(properties, func(spec collectionViewProperty) bool {
			switch coll.Schema[spec.Property].Type {
			case "created_by", "last_edited_by":
				for _, id := range rowIDs {
					value := rm.Block[NormalizeID(id)].Properties[spec.Property]
					if !rm.spendWork(8+textWork(value)) || !collectionPropertyValueEmpty(value) {
						return false
					}
				}
				return true
			}
			return false
		})
		if len(properties) == 0 {
			properties = []collectionViewProperty{{Property: "title", Width: 280}}
		}
		if groups := groupsForView(); len(groups) > 0 {
			renderCollectionGroupedTable(out, rm, coll, view, groups, properties, input)
		} else {
			renderCollectionTable(out, rm, coll, view, rowIDs, properties, input)
		}
		return
	}
	properties := visibleCollectionProperties(view, coll)
	switch view.Type {
	case "list":
		if groups := groupsForView(); len(groups) > 0 {
			renderCollectionGroupedList(out, rm, coll, groups, properties, input)
		} else {
			renderCollectionList(out, rm, coll, rowIDs, properties, input)
		}
	case "board":
		renderCollectionBoard(out, rm, coll, view, groupsForView(), rowIDs, properties, input)
	case "calendar":
		renderCollectionCalendar(out, rm, coll, view, rowIDs, properties, input)
	case "timeline":
		renderCollectionTimeline(out, rm, coll, view, rowIDs, properties, input)
	default:
		viewType := sanitizeClassToken(firstNonBlank(view.Type, "list"))
		if groups := groupsForView(); len(groups) > 0 {
			renderCollectionGroupedCards(out, rm, coll, groups, properties, viewType, input, collectionCoverConfig(view))
		} else {
			renderCollectionCards(out, rm, coll, rowIDs, properties, viewType, input, collectionCoverConfig(view))
		}
	}
}

func renderCollectionPlaceholder(out *strings.Builder, text string, input RenderInput) {
	out.WriteString(`<div class="notion-collection-placeholder">`)
	out.WriteString(firstText(text, input.t("notion.database_view", "Database view")))
	out.WriteString(`</div>`)
}

func renderCollectionTable(out *strings.Builder, rm recordMap, coll collection, view collectionView, rowIDs []string, properties []collectionViewProperty, input RenderInput) {
	if !rm.charge(coll.bytes + view.bytes) {
		return
	}
	className := "notion-collection-table"
	defaultWrap := boolValue(view.Format["table_wrap"])
	if defaultWrap {
		className += " notion-collection-table--wrap"
	}
	out.WriteString(`<div class="notion-table-wrap"` + scrollRegion(input.t("notion.table", "Table")) + `><table class="`)
	out.WriteString(className)
	out.WriteString(`"><colgroup>`)
	for _, spec := range properties {
		out.WriteString(`<col style="width:`)
		out.WriteString(strconv.Itoa(spec.Width))
		out.WriteString(`px">`)
	}
	out.WriteString(`</colgroup><thead><tr>`)
	for _, spec := range properties {
		out.WriteString(`<th scope="col"`)
		writeCollectionCellClass(out, spec, false)
		out.WriteString(`>`)
		renderCollectionPropertyHead(out, coll, spec.Property)
		out.WriteString(`</th>`)
	}
	out.WriteString(`</tr></thead><tbody>`)
	for _, id := range rowIDs {
		row, ok := rm.Block[NormalizeID(id)]
		if !ok {
			continue
		}
		if !rm.withinOutput() {
			break
		}
		out.WriteString(`<tr>`)
		for _, spec := range properties {
			if !rm.withinOutput() {
				return
			}
			wrap := defaultWrap
			if spec.Wrap != nil {
				wrap = *spec.Wrap
			}
			out.WriteString(`<td`)
			writeCollectionCellClass(out, spec, spec.Property == "title")
			if tooltip := collectionCellTooltip(row, coll, spec.Property, wrap); tooltip != "" {
				out.WriteString(` data-notion-cell-tooltip`)
				out.WriteString(attr("title", tooltip))
			}
			out.WriteString(`>`)
			if cell := collectionPropertyHTML(rm, row, coll, spec.Property, input); strings.TrimSpace(cell) != "" {
				out.WriteString(cell)
			} else {
				out.WriteString(`&nbsp;`)
			}
			out.WriteString(`</td>`)
		}
		out.WriteString(`</tr>`)
	}
	out.WriteString(`</tbody></table></div>`)
}

func writeCollectionCellClass(out *strings.Builder, spec collectionViewProperty, title bool) {
	classes := make([]string, 0, 2)
	if title {
		classes = append(classes, "notion-collection-cell--title")
	}
	if spec.Wrap != nil {
		if *spec.Wrap {
			classes = append(classes, "notion-collection-cell--wrap")
		} else {
			classes = append(classes, "notion-collection-cell--nowrap")
		}
	}
	if len(classes) > 0 {
		out.WriteString(` class="`)
		out.WriteString(strings.Join(classes, " "))
		out.WriteString(`"`)
	}
}

func collectionCellTooltip(row block, coll collection, property string, wrap bool) string {
	if wrap {
		return ""
	}
	schema := coll.Schema[property]
	switch schema.Type {
	case "title", "url", "email", "phone_number", "text":
	default:
		return ""
	}
	value := propertyText(row.Properties[property], schema.Type)
	if len([]rune(value)) <= 32 {
		return ""
	}
	return value
}

func renderCollectionPropertyHead(out *strings.Builder, coll collection, property string) {
	schema := collectionProperty{}
	if current, ok := coll.Schema[property]; ok {
		schema = current
	}
	schemaType := firstNonBlank(schema.Type, property)
	out.WriteString(`<span class="notion-property-head"><span class="notion-property-head__icon notion-property-head__icon--`)
	out.WriteString(html.EscapeString(sanitizeClassToken(schemaType)))
	out.WriteString(`" aria-hidden="true"></span><span class="notion-property-head__label">`)
	out.WriteString(html.EscapeString(collectionPropertyName(coll, property)))
	out.WriteString(`</span></span>`)
}

func renderCollectionGroupedTable(out *strings.Builder, rm recordMap, coll collection, view collectionView, groups []collectionGroup, properties []collectionViewProperty, input RenderInput) {
	renderCollectionGroups(out, rm, groups, input, func(rowIDs []string) {
		renderCollectionTable(out, rm, coll, view, rowIDs, properties, input)
	})
}

func renderCollectionCards(out *strings.Builder, rm recordMap, coll collection, rowIDs []string, properties []string, viewType string, input RenderInput, covers ...map[string]any) {
	out.WriteString(`<div class="notion-collection__cards">`)
	for _, id := range rowIDs {
		row, ok := rm.Block[NormalizeID(id)]
		if !ok {
			continue
		}
		renderCollectionCard(out, rm, row, coll, properties, viewType, input, covers...)
	}
	out.WriteString(`</div>`)
}

func renderCollectionGroupedCards(out *strings.Builder, rm recordMap, coll collection, groups []collectionGroup, properties []string, viewType string, input RenderInput, covers ...map[string]any) {
	renderCollectionGroups(out, rm, groups, input, func(rowIDs []string) {
		renderCollectionCards(out, rm, coll, rowIDs, properties, viewType, input, covers...)
	})
}

func renderCollectionCard(out *strings.Builder, rm recordMap, row block, coll collection, properties []string, viewType string, input RenderInput, covers ...map[string]any) {
	if !rm.withinOutput() {
		return
	}
	out.WriteString(`<article class="notion-collection-card notion-collection-card--`)
	out.WriteString(html.EscapeString(viewType))
	out.WriteString(`">`)
	if viewType != "calendar" && viewType != "timeline" {
		out.WriteString(collectionCoverHTML(rm, row, input, covers...))
	}
	title := collectionPropertyHTML(rm, row, coll, "title", input)
	out.WriteString(`<strong>`)
	out.WriteString(firstText(title, input.t("notion.untitled", "Untitled")))
	out.WriteString(`</strong>`)
	for _, property := range properties {
		if !rm.withinOutput() {
			return
		}
		if property == "title" {
			continue
		}
		value := collectionPropertyHTML(rm, row, coll, property, input)
		if value == "" {
			continue
		}
		out.WriteString(`<dl><dt>`)
		out.WriteString(html.EscapeString(collectionPropertyName(coll, property)))
		out.WriteString(`</dt><dd>`)
		out.WriteString(value)
		out.WriteString(`</dd></dl>`)
	}
	out.WriteString(`</article>`)
}

func renderCollectionBoard(out *strings.Builder, rm recordMap, coll collection, view collectionView, groups []collectionGroup, rowIDs, properties []string, input RenderInput) {
	cover := collectionCoverConfig(view)
	if len(groups) == 0 {
		renderCollectionCards(out, rm, coll, rowIDs, properties, "board", input, cover)
		return
	}
	out.WriteString(`<div class="notion-collection-board">`)
	for _, group := range groups {
		if !rm.withinOutput() {
			break
		}
		if !group.Hidden {
			renderBoardLane(out, rm, coll, boardColumnHeading(rm, group, input), group.RowIDs, properties, input, cover)
		}
	}
	out.WriteString(`</div>`)
}

func renderBoardLane(out *strings.Builder, rm recordMap, coll collection, heading string, ids, properties []string, input RenderInput, cover map[string]any) {
	out.WriteString(`<section class="notion-collection-board__lane"><h3>`)
	out.WriteString(html.EscapeString(heading))
	out.WriteString(`</h3><div class="notion-collection-board__cards">`)
	for _, id := range ids {
		if row, ok := rm.Block[NormalizeID(id)]; ok {
			renderCollectionCard(out, rm, row, coll, properties, "board", input, cover)
		}
	}
	out.WriteString(`</div></section>`)
}

func renderCollectionCalendar(out *strings.Builder, rm recordMap, coll collection, view collectionView, rowIDs []string, properties []string, input RenderInput) {
	dateProperty := collectionDateProperty(view, coll, properties, "calendar")
	buckets, unscheduled := collectionDateBuckets(rm, coll, rowIDs, dateProperty, input)
	if len(buckets) == 0 && len(unscheduled) == 0 {
		renderCollectionCards(out, rm, coll, rowIDs, properties, "calendar", input)
		return
	}
	if collectionHideUnscheduled(view, "calendar") {
		unscheduled = nil
	}
	out.WriteString(`<div class="notion-collection-calendar">`)
	for _, bucket := range buckets {
		out.WriteString(`<section class="notion-collection-calendar__day"><h3>`)
		if bucket.Key != "" {
			out.WriteString(`<time datetime="`)
			out.WriteString(html.EscapeString(bucket.Key))
			out.WriteString(`">`)
			out.WriteString(html.EscapeString(bucket.Label))
			out.WriteString(`</time>`)
		} else {
			out.WriteString(html.EscapeString(bucket.Label))
		}
		out.WriteString(`</h3><div class="notion-collection-calendar__cards">`)
		for _, id := range bucket.RowIDs {
			if row, ok := rm.Block[NormalizeID(id)]; ok {
				cardProps := properties
				if bucket.Detailed[id] && !slices.Contains(properties, dateProperty) {
					cardProps = append([]string{dateProperty}, properties...)
				}
				renderCollectionCard(out, rm, row, coll, cardProps, "calendar", input)
			}
		}
		out.WriteString(`</div></section>`)
	}
	if len(unscheduled) > 0 {
		out.WriteString(`<section class="notion-collection-calendar__day notion-collection-calendar__day--unscheduled"><h3>`)
		out.WriteString(html.EscapeString(input.t("notion.no_date", "No date")))
		out.WriteString(`</h3><div class="notion-collection-calendar__cards">`)
		for _, id := range unscheduled {
			if row, ok := rm.Block[NormalizeID(id)]; ok {
				renderCollectionCard(out, rm, row, coll, properties, "calendar", input)
			}
		}
		out.WriteString(`</div></section>`)
	}
	out.WriteString(`</div>`)
}

func renderCollectionTimeline(out *strings.Builder, rm recordMap, coll collection, view collectionView, rowIDs []string, properties []string, input RenderInput) {
	dateProperty := collectionDateProperty(view, coll, properties, "timeline")
	entries, unscheduled := collectionTimelineEntries(rm, coll, rowIDs, dateProperty, configuredDateProperty(view, "timeline_by_end"), input)
	if len(entries) == 0 && len(unscheduled) == 0 {
		renderCollectionCards(out, rm, coll, rowIDs, properties, "timeline", input)
		return
	}
	// Hide the "No date" section only on an explicit view setting.
	if collectionHideUnscheduled(view, "timeline") {
		unscheduled = nil
	}
	if len(entries) == 0 {
		renderCollectionTimelineList(out, rm, coll, entries, unscheduled, properties, input)
		return
	}
	minDate, maxDate := entries[0].Start, entries[0].End
	for _, entry := range entries[1:] {
		if entry.Start.Before(minDate) {
			minDate = entry.Start
		}
		if entry.End.After(maxDate) {
			maxDate = entry.End
		}
	}
	dayCount := daysBetween(minDate, maxDate) + 1
	if dayCount <= 0 || dayCount > 120 {
		renderCollectionTimelineList(out, rm, coll, entries, unscheduled, properties, input)
		return
	}
	out.WriteString(`<div class="notion-collection-timeline">`)
	out.WriteString(`<div class="notion-collection-timeline__axis" style="--notion-timeline-days:`)
	out.WriteString(strconv.Itoa(dayCount))
	out.WriteString(`" aria-hidden="true">`)
	axisLayout := rm.dateLayouts(input).shortDate
	for day := 0; day < dayCount; day++ {
		current := minDate.AddDate(0, 0, day)
		out.WriteString(`<span>`)
		out.WriteString(html.EscapeString(current.Format(axisLayout)))
		out.WriteString(`</span>`)
	}
	out.WriteString(`</div>`)
	for _, entry := range entries {
		row, ok := rm.Block[entry.RowID]
		if !ok {
			continue
		}
		start := daysBetween(minDate, entry.Start) + 1
		span := daysBetween(entry.Start, entry.End) + 1
		if start < 1 {
			start = 1
		}
		if span < 1 {
			span = 1
		}
		if start+span-1 > dayCount {
			span = dayCount - start + 1
		}
		if !rm.withinOutput() {
			break
		}
		out.WriteString(`<article class="notion-collection-timeline__item" style="--notion-timeline-days:`)
		out.WriteString(strconv.Itoa(dayCount))
		out.WriteString(`;--notion-timeline-start:`)
		out.WriteString(strconv.Itoa(start))
		out.WriteString(`;--notion-timeline-span:`)
		out.WriteString(strconv.Itoa(span))
		out.WriteString(`"><div class="notion-collection-timeline__date"><time datetime="`)
		out.WriteString(html.EscapeString(entry.StartKey))
		out.WriteString(`">`)
		out.WriteString(html.EscapeString(entry.Label))
		out.WriteString(`</time></div><div class="notion-collection-timeline__bar">`)
		renderCollectionCard(out, rm, row, coll, properties, "timeline", input)
		out.WriteString(`</div></article>`)
	}
	if len(unscheduled) > 0 {
		out.WriteString(`<section class="notion-collection-timeline__unscheduled"><h3>`)
		out.WriteString(html.EscapeString(input.t("notion.no_date", "No date")))
		out.WriteString(`</h3>`)
		for _, id := range unscheduled {
			if row, ok := rm.Block[NormalizeID(id)]; ok {
				renderCollectionCard(out, rm, row, coll, properties, "timeline", input)
			}
		}
		out.WriteString(`</section>`)
	}
	out.WriteString(`</div>`)
}

func renderCollectionTimelineList(out *strings.Builder, rm recordMap, coll collection, entries []collectionTimelineEntry, unscheduled []string, properties []string, input RenderInput) {
	out.WriteString(`<div class="notion-collection-timeline">`)
	for _, entry := range entries {
		row, ok := rm.Block[entry.RowID]
		if !ok {
			continue
		}
		if !rm.withinOutput() {
			break
		}
		out.WriteString(`<article class="notion-collection-timeline__item notion-collection-timeline__item--list"><div class="notion-collection-timeline__date"><time datetime="`)
		out.WriteString(html.EscapeString(entry.StartKey))
		out.WriteString(`">`)
		out.WriteString(html.EscapeString(entry.Label))
		out.WriteString(`</time></div><div class="notion-collection-timeline__bar">`)
		renderCollectionCard(out, rm, row, coll, properties, "timeline", input)
		out.WriteString(`</div></article>`)
	}
	if len(unscheduled) > 0 {
		out.WriteString(`<section class="notion-collection-timeline__unscheduled"><h3>`)
		out.WriteString(html.EscapeString(input.t("notion.no_date", "No date")))
		out.WriteString(`</h3>`)
		for _, id := range unscheduled {
			if row, ok := rm.Block[NormalizeID(id)]; ok {
				renderCollectionCard(out, rm, row, coll, properties, "timeline", input)
			}
		}
		out.WriteString(`</section>`)
	}
	out.WriteString(`</div>`)
}

func renderCollectionList(out *strings.Builder, rm recordMap, coll collection, rowIDs []string, properties []string, input RenderInput) {
	out.WriteString(`<div class="notion-collection-list">`)
	for _, id := range rowIDs {
		row, ok := rm.Block[NormalizeID(id)]
		if !ok {
			continue
		}
		if !rm.withinOutput() {
			break
		}
		out.WriteString(`<article class="notion-collection-list__item">`)
		title := collectionPropertyHTML(rm, row, coll, "title", input)
		out.WriteString(`<strong>`)
		out.WriteString(firstText(title, input.t("notion.untitled", "Untitled")))
		out.WriteString(`</strong>`)
		renderCollectionInlineProperties(out, rm, row, coll, properties, input)
		out.WriteString(`</article>`)
	}
	out.WriteString(`</div>`)
}

func renderCollectionGroupedList(out *strings.Builder, rm recordMap, coll collection, groups []collectionGroup, properties []string, input RenderInput) {
	renderCollectionGroups(out, rm, groups, input, func(rowIDs []string) {
		renderCollectionList(out, rm, coll, rowIDs, properties, input)
	})
}

func renderCollectionAggregations(out *strings.Builder, rm recordMap, view collectionView, coll collection, query collectionQuery, input RenderInput) {
	results := query.CollectionGroupResults.AggregationResults
	if len(results) == 0 && len(query.Calculations) == 0 {
		return
	}
	configs := notionrecordmap.ViewCalculations(view.Query2, view.Query, view.Format)
	var b strings.Builder
	for i, config := range configs {
		if config.Property == "" && config.Aggregator == "" {
			continue
		}
		result, ok := query.Calculations[config.Key()]
		if !ok {
			if len(query.Calculations) > 0 || i >= len(results) {
				continue
			}
			result = results[i]
		}
		value := collectionAggregationValue(result, config, coll, input)
		if value == "" {
			continue
		}
		label := collectionAggregationLabel(config, coll, input)
		if label == "" {
			label = input.t("notion.result", "Result")
		}
		if rm.spendExpansion(len(label) + len(value)); !rm.withinOutput() {
			return
		}
		b.WriteString(`<span><strong>`)
		b.WriteString(html.EscapeString(label))
		b.WriteString(`</strong> `)
		b.WriteString(html.EscapeString(value))
		b.WriteString(`</span>`)
	}
	if b.Len() == 0 {
		return
	}
	out.WriteString(`<div class="notion-collection-aggregations">`)
	out.WriteString(b.String())
	out.WriteString(`</div>`)
}

func collectionAggregationLabel(config notionrecordmap.CollectionCalculation, coll collection, input RenderInput) string {
	aggregator := collectionAggregatorLabel(config.Aggregator, input)
	property := strings.TrimSpace(config.Property)
	if property == "" {
		return aggregator
	}
	propertyName := collectionPropertyName(coll, property)
	if aggregator == "" {
		return propertyName
	}
	return propertyName + " " + aggregator
}

func collectionAggregatorLabel(value string, input RenderInput) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "count":
		return input.t("notion.calc_count", "Count")
	case "count_values":
		return input.t("notion.calc_count_values", "Count values")
	case "count_unique", "count_unique_values", "unique":
		return input.t("notion.calc_unique", "Unique")
	case "empty", "count_empty":
		return input.t("notion.calc_empty", "Empty")
	case "not_empty", "count_not_empty":
		return input.t("notion.calc_not_empty", "Not empty")
	case "percent_empty":
		return input.t("notion.calc_percent_empty", "% empty")
	case "percent_not_empty":
		return input.t("notion.calc_percent_not_empty", "% not empty")
	case "sum":
		return input.t("notion.calc_sum", "Sum")
	case "average", "mean":
		return input.t("notion.calc_average", "Average")
	case "median":
		return input.t("notion.calc_median", "Median")
	case "min", "minimum":
		return input.t("notion.calc_min", "Min")
	case "max", "maximum":
		return input.t("notion.calc_max", "Max")
	case "range":
		return input.t("notion.calc_range", "Range")
	case "date_range":
		return input.t("notion.calc_date_range", "Date range")
	case "earliest_date":
		return input.t("notion.calc_earliest", "Earliest")
	case "latest_date":
		return input.t("notion.calc_latest", "Latest")
	case "checked":
		return input.t("notion.calc_checked", "Checked")
	case "unchecked":
		return input.t("notion.calc_unchecked", "Unchecked")
	case "percent_checked":
		return input.t("notion.calc_percent_checked", "% checked")
	case "percent_unchecked":
		return input.t("notion.calc_percent_unchecked", "% unchecked")
	default:
		return ""
	}
}

func yesNo(value bool, input RenderInput) string {
	if value {
		return input.t("notion.yes", "Yes")
	}
	return input.t("notion.no", "No")
}

func collectionAggregationValue(result collectionAggregationResult, config notionrecordmap.CollectionCalculation, coll collection, input RenderInput) string {
	return collectionAggregationValueAny(result.Value, result.Type, config, coll, input)
}

func collectionAggregationValueAny(value any, resultType string, config notionrecordmap.CollectionCalculation, coll collection, input RenderInput) string {
	if value == nil {
		return ""
	}
	if nested, ok := value.(map[string]any); ok {
		if label, _, _ := formatDateRangeMention(nested, localizedDateLayouts(input)); label != "" {
			return label
		}
		if nestedValue, exists := nested["value"]; exists {
			return collectionAggregationValueAny(nestedValue, stringValue(nested["type"]), config, coll, input)
		}
		return ""
	}
	if number, ok := numberValue(value); ok && !math.IsNaN(number) && !math.IsInf(number, 0) {
		return formatCollectionAggregationNumber(number, resultType, config, coll)
	}
	if checked, ok := value.(bool); ok {
		return yesNo(checked, input)
	}
	if text := propertyText(value, resultType); text != "" || rawPropertyText(value) != "" {
		return text
	}
	text := stringValue(value)
	if text == "" || text == "<nil>" {
		return ""
	}
	return text
}

func formatCollectionAggregationNumber(value float64, resultType string, config notionrecordmap.CollectionCalculation, coll collection) string {
	value = displayComputedNumber(value)
	aggregator := strings.ToLower(strings.TrimSpace(config.Aggregator))
	if strings.HasPrefix(aggregator, "percent_") || strings.EqualFold(resultType, "percent") {
		return formatCollectionNumber(value, "percent")
	}
	if property, ok := coll.Schema[config.Property]; ok {
		switch property.Type {
		case "number", "formula", "rollup":
			if format := strings.TrimSpace(property.NumberFormat); format != "" && collectionAggregatorUsesPropertyNumberFormat(aggregator) {
				return formatCollectionNumber(value, format)
			}
		}
	}
	return formatFloat(value)
}

func collectionAggregatorUsesPropertyNumberFormat(aggregator string) bool {
	switch aggregator {
	case "sum", "average", "mean", "median", "min", "minimum", "max", "maximum", "range":
		return true
	default:
		return false
	}
}

func renderCollectionInlineProperties(out *strings.Builder, rm recordMap, row block, coll collection, properties []string, input RenderInput) {
	wrote := false
	for _, property := range properties {
		if !rm.withinOutput() {
			return
		}
		if property == "title" {
			continue
		}
		value := collectionPropertyHTML(rm, row, coll, property, input)
		if value == "" {
			continue
		}
		if !wrote {
			out.WriteString(`<dl>`)
			wrote = true
		}
		out.WriteString(`<dt>`)
		out.WriteString(html.EscapeString(collectionPropertyName(coll, property)))
		out.WriteString(`</dt><dd>`)
		out.WriteString(value)
		out.WriteString(`</dd>`)
	}
	if wrote {
		out.WriteString(`</dl>`)
	}
}

func collectionRowIDs(query collectionQuery) []string {
	out := query.CollectionGroupResults.BlockIDs
	if len(out) == 0 && len(query.Results) > 0 {
		keys := make([]string, 0, len(query.Results))
		for key := range query.Results {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			out = append(out, query.Results[key].BlockIDs...)
		}
	}
	return notionrecordmap.DedupeStrings(out)
}

func collectionCoverConfig(view collectionView) map[string]any {
	key := "gallery_cover"
	if view.Type == "board" {
		key = "board_cover"
	}
	value, _ := view.Format[key].(map[string]any)
	return value
}

func collectionIconBlock(blk block, icon string) block {
	if icon != "" {
		blk.Format = maps.Clone(blk.Format)
		if blk.Format == nil {
			blk.Format = map[string]any{}
		}
		blk.Format["page_icon"] = icon
	}
	return blk
}

func collectionCardClasses(view collectionView) string {
	if view.Type != "gallery" && view.Type != "board" {
		return ""
	}
	prefix := view.Type + "_cover_"
	var classes string
	if size := stringValue(view.Format[prefix+"size"]); size == "small" || size == "large" {
		classes = " notion-collection--" + size
	}
	if view.Format[prefix+"aspect"] == "contain" {
		classes += " notion-collection--contain"
	}
	return classes
}
