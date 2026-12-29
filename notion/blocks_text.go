package notion

import (
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type notionBreadcrumbItem struct {
	PageID string
	Title  string
	Href   string
}

func renderBreadcrumbBlock(out *strings.Builder, rm recordMap, input RenderInput) {
	items := notionBreadcrumbItems(rm, input)
	if len(items) == 0 {
		return
	}
	out.WriteString(`<nav class="notion-breadcrumb" aria-label="`)
	out.WriteString(html.EscapeString(input.t("nav.breadcrumb", "Breadcrumb")))
	out.WriteString(`"><ol>`)
	for i, item := range items {
		current := i == len(items)-1
		if current {
			out.WriteString(`<li aria-current="page"><span>`)
			out.WriteString(html.EscapeString(item.Title))
			out.WriteString(`</span></li>`)
			continue
		}
		out.WriteString(`<li>`)
		if item.Href != "" {
			out.WriteString(`<a`)
			out.WriteString(attr("href", item.Href))
			out.WriteString(`>`)
			out.WriteString(html.EscapeString(item.Title))
			out.WriteString(`</a>`)
		} else {
			out.WriteString(`<span>`)
			out.WriteString(html.EscapeString(item.Title))
			out.WriteString(`</span>`)
		}
		out.WriteString(`</li>`)
	}
	out.WriteString(`</ol></nav>`)
}

func notionBreadcrumbItems(rm recordMap, input RenderInput) []notionBreadcrumbItem {
	currentID := NormalizeID(input.PageID)
	if currentID == "" {
		return nil
	}
	seen := map[string]struct{}{}
	items := make([]notionBreadcrumbItem, 0, 4)
	for id := currentID; id != "" && len(items) < 12; {
		if _, ok := seen[id]; ok {
			break
		}
		seen[id] = struct{}{}
		page, ok := rm.readPage(id)
		if !ok || !isPageBlock(page.Type) {
			break
		}
		items = append(items, notionBreadcrumbItem{
			PageID: id,
			Title:  firstNonBlank(plainText(pageTitleValue(rm, page)), "Page"),
			Href:   notionPageHrefForInput(input, id),
		})
		id = NormalizeID(page.ParentID)
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items
}

func renderLinkedPageBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput) {
	pageID, ok := linkedPageID(blk)
	if _, exists := rm.Block[pageID]; blk.Type == "alias" && !exists && plainText(blk.titleDecoration()) == "" {
		return
	}
	untitled := escapeText(input.t("notion.untitled", "Untitled"))
	if ok {
		href := notionPageHrefForInput(input, pageID)
		if href == "" && blk.Type == "collection_view_page" && IsNormalizedID(pageID) {
			href = "https://www.notion.so/" + strings.ReplaceAll(pageID, "-", "")
		}
		if href != "" {
			// The title sits inside the link, so its page mentions must not
			// become links of their own.
			linkTitle := richTextWithResolver(pageTitleValue(rm, blk), linkedTitleMentionResolver(rm, input))
			out.WriteString(`<p class="notion-subpage"><a`)
			out.WriteString(attr("href", href))
			out.WriteString(`>`)
			renderLinkedPageIcon(out, rm, blk, pageID, input)
			out.WriteString(withoutLinks(linkedPageTitle(rm, pageID, input, linkTitle, untitled)))
			out.WriteString(`</a></p>`)
			return
		}
	}
	text := richTextWithResolver(blk.titleDecoration(), notionMentionResolver(rm, input))
	title := linkedPageTitle(rm, pageID, input, text, untitled)
	if title != "" {
		out.WriteString(`<p class="notion-alias">`)
		renderLinkedPageIcon(out, rm, blk, pageID, input)
		out.WriteString(title)
		out.WriteString(`</p>`)
	}
}

func renderLinkedPageIcon(out *strings.Builder, rm recordMap, blk block, pageID string, input RenderInput) {
	if page, ok := rm.readPage(pageID); ok && isPageBlock(page.Type) {
		renderPageIcon(out, rm, page, input)
		return
	}
	renderPageIcon(out, rm, blk, input)
}

func linkedPageTitle(rm recordMap, pageID string, input RenderInput, title, untitled string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	page, ok := rm.readPage(pageID)
	if !ok || (page.Type != "page" && !isDatabaseBlock(page.Type)) {
		return untitled
	}
	return firstNonBlank(richTextWithResolver(pageTitleValue(rm, page), linkedTitleMentionResolver(rm, input)), untitled)
}

func isPageBlock(kind string) bool { return kind == "page" || kind == "collection_view_page" }

func linkedPageID(blk block) (string, bool) {
	if isPageBlock(blk.Type) {
		return normalizedPageID(blk.ID)
	}
	for _, key := range []string{"alias_pointer", "page_pointer", "link_to_page", "block_pointer"} {
		if pageID, ok := normalizedPageID(pointerID(blk.Format[key])); ok {
			return pageID, true
		}
	}
	for _, key := range []string{"page_id", "target_page_id"} {
		if pageID, ok := normalizedPageID(stringValue(blk.Format[key])); ok {
			return pageID, true
		}
	}
	return "", false
}

func renderHeading(out *strings.Builder, rm recordMap, level int, text string, blk block) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if level < 1 || level > 5 {
		level = 3
	}
	tag := "h" + fmt.Sprint(level)
	out.WriteString(`<`)
	out.WriteString(tag)
	out.WriteString(` dir="auto"`)
	out.WriteString(blockClassAttr(blk))
	if anchor := headingAnchor(blk.ID); anchor != "" {
		out.WriteString(` id="`)
		out.WriteString(html.EscapeString(rm.uniqueElementID(anchor)))
		out.WriteString(`"`)
	}
	out.WriteString(`>`)
	out.WriteString(text)
	out.WriteString(`</`)
	out.WriteString(tag)
	out.WriteString(`>`)
}

func renderToggleHeading(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int, level int, text string) bool {
	if !boolValue(blk.Format["toggleable"]) {
		return false
	}
	if level < 1 || level > 5 {
		level = 3
	}
	out.WriteString(`<details`)
	out.WriteString(blockClassAttr(blk, "notion-toggle-heading", "notion-toggle-heading--h"+fmt.Sprint(level)))
	if anchor := headingAnchor(blk.ID); anchor != "" {
		out.WriteString(` id="`)
		out.WriteString(html.EscapeString(rm.uniqueElementID(anchor)))
		out.WriteString(`"`)
	}
	headingTag := "h" + fmt.Sprint(level)
	out.WriteString(">")
	renderSummaryStart(out, text, input)
	if strings.TrimSpace(text) != "" {
		out.WriteString("<")
		out.WriteString(headingTag)
		out.WriteString(` class="notion-toggle-heading__title">`)
		out.WriteString(text)
		out.WriteString(`</`)
		out.WriteString(headingTag)
		out.WriteString(">")
	}
	out.WriteString(`</summary>`)
	renderChildren(out, rm, blk, input, depth)
	out.WriteString(`</details>`)
	return true
}

func renderSummaryStart(out *strings.Builder, text string, input RenderInput) {
	out.WriteString(`<summary dir="auto"`)
	if strings.TrimSpace(text) == "" {
		out.WriteString(attr("aria-label", input.t("notion.toggle_details", "Details")))
	}
	out.WriteString(">")
}

func notionIsHeading(blockType string) bool {
	switch blockType {
	case "header", "sub_header", "sub_sub_header", "header_4":
		return true
	default:
		return false
	}
}

func notionHeadingLevel(blockType string) int {
	// RenderPage emits the page title as the body's single h1 (renderPageTitle).
	// Notion content headings therefore start at h2.
	switch blockType {
	case "header":
		return 2
	case "sub_header":
		return 3
	case "sub_sub_header":
		return 4
	case "header_4":
		return 5
	default:
		return 3
	}
}

func blockClassAttr(blk block, classes ...string) string {
	if color := notionBlockColorClass(blk); color != "" {
		classes = append(classes, color)
	}
	if len(classes) == 0 {
		return ""
	}
	return ` class="` + html.EscapeString(strings.Join(classes, " ")) + `"`
}

func renderButtonBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, text string) {
	classes := []string{"notion-button"}
	if color := notionBlockColorClass(blk); color != "" {
		classes = append(classes, color)
	}
	label := buttonLabelHTML(rm, blk, text, input)
	if href := buttonActionHref(rm, blk, input); href != "" {
		out.WriteString(`<div class="notion-button-block"><a class="`)
		out.WriteString(html.EscapeString(strings.Join(append(classes, "notion-button--link"), " ")))
		out.WriteString(`"`)
		out.WriteString(attr("href", href))
		if !strings.HasPrefix(href, "/") {
			out.WriteString(` rel="noopener noreferrer"`)
		}
		out.WriteString(`><span class="notion-button__label">`)
		out.WriteString(label)
		out.WriteString(`</span></a></div>`)
		return
	}
	out.WriteString(`<div class="notion-button-block"><button type="button" class="`)
	out.WriteString(html.EscapeString(strings.Join(append(classes, "notion-button--inert"), " ")))
	out.WriteString(`" disabled aria-disabled="true"><span class="notion-button__label">`)
	out.WriteString(label)
	out.WriteString(`</span></button></div>`)
}

func buttonLabelHTML(rm recordMap, blk block, text string, input RenderInput) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	if automation, ok := automationForBlock(rm, blk); ok && strings.TrimSpace(automation.Properties.Name) != "" {
		return html.EscapeString(automation.Properties.Name)
	}
	return html.EscapeString(input.t("notion.button", "Button"))
}

func buttonActionHref(rm recordMap, blk block, input RenderInput) string {
	automation, ok := automationForBlock(rm, blk)
	if !ok || len(automation.ActionIDs) == 0 {
		return ""
	}
	action, ok := automationActionByID(rm, automation.ActionIDs[0])
	if !ok || action.Type != "open_page" {
		return ""
	}
	switch action.Config.Target.Type {
	case "url":
		return safeButtonURL(action.Config.Target.URL)
	case "page":
		pageID, ok := normalizedPageID(action.Config.Target.PageID)
		if !ok {
			return ""
		}
		return notionPageHrefForInput(input, pageID)
	default:
		return ""
	}
}

func automationForBlock(rm recordMap, blk block) (automation, bool) {
	return automationByID(rm, stringValue(blk.Format["automation_id"]))
}

func automationByID(rm recordMap, id string) (automation, bool) {
	if len(rm.Automation) == 0 {
		return automation{}, false
	}
	for _, candidate := range idCandidates(id) {
		if automation, ok := rm.Automation[candidate]; ok {
			if !rm.spendWork(len(automation.Properties.Name)) {
				return automation, false
			}
			if len(automation.ActionIDs) > 0 && !rm.spendWork(len(automation.ActionIDs[0])) {
				return automation, false
			}
			return automation, true
		}
	}
	return automation{}, false
}

func automationActionByID(rm recordMap, id string) (automationAction, bool) {
	if len(rm.AutomationAction) == 0 {
		return automationAction{}, false
	}
	for _, candidate := range idCandidates(id) {
		if action, ok := rm.AutomationAction[candidate]; ok {
			if !rm.spendWork(len(action.Config.Target.URL) + len(action.Config.Target.PageID)) {
				return action, false
			}
			return action, true
		}
	}
	return automationAction{}, false
}

func idCandidates(id string) []string {
	normalized := NormalizeID(id)
	compact := strings.ReplaceAll(normalized, "-", "")
	out := []string{}
	for _, candidate := range []string{id, normalized, compact} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		duplicate := false
		for _, existing := range out {
			if existing == candidate {
				duplicate = true
				break
			}
		}
		if !duplicate {
			out = append(out, candidate)
		}
	}
	return out
}

func columnRatioStyle(blk block) string {
	ratio, ok := numberValue(blk.Format["column_ratio"])
	if !ok || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 {
		return ""
	}
	ratio = min(max(ratio, 0.05), 1)
	return ` style="--notion-column-ratio:` + strconv.FormatFloat(ratio, 'f', 4, 64) + `"`
}

func renderTabBlock(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	tabIDs := make([]string, 0, len(blk.Content))
	for _, rawID := range blk.Content {
		if !rm.charge(8 + len(rawID)) {
			return
		}
		id := NormalizeID(rawID)
		if _, ok := rm.Block[id]; ok {
			tabIDs = append(tabIDs, id)
		}
	}
	if len(tabIDs) == 0 {
		out.WriteString(`<div class="notion-tab-block notion-blank" aria-hidden="true">&nbsp;</div>`)
		return
	}
	base := elementIDToken(blk.ID)
	if base == "" {
		base = "block"
	}
	base = rm.uniqueElementID("notion-tab-" + base)
	out.WriteString(`<div class="notion-tab-block" data-notion-tabs>`)
	out.WriteString(`<div class="notion-tab-list" role="tablist" aria-label="`)
	out.WriteString(html.EscapeString(input.t("notion.tabs", "Tabs")))
	out.WriteString(`">`)
	for i, tabID := range tabIDs {
		if !rm.withinOutput() {
			break
		}
		tab, ok := rm.readPage(tabID)
		if !ok {
			break
		}
		label := plainText(tab.titleDecoration())
		if label == "" {
			label = input.t("notion.tab", "Tab") + " " + strconv.Itoa(i+1)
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
		renderPageIcon(out, rm, tab, input)
		out.WriteString(`<span class="notion-tab-button__label">`)
		out.WriteString(html.EscapeString(label))
		out.WriteString(`</span></button>`)
	}
	out.WriteString(`</div>`)
	for i, tabID := range tabIDs {
		if !rm.withinOutput() {
			break
		}
		tab := rm.Block[tabID]
		buttonID, panelID := notionTabIDs(base, i)
		out.WriteString(`<section class="notion-tab-panel" role="tabpanel" tabindex="0" id="`)
		out.WriteString(html.EscapeString(panelID))
		out.WriteString(`" aria-labelledby="`)
		out.WriteString(html.EscapeString(buttonID))
		out.WriteString(`" data-notion-tab-panel>`)
		if len(tab.Content) > 0 {
			renderBlockList(out, rm, tab.Content, input, depth+1)
		} else {
			out.WriteString(`<p class="notion-blank" aria-hidden="true">&nbsp;</p>`)
		}
		out.WriteString(`</section>`)
	}
	out.WriteString(`</div>`)
}

// notionTabIDs returns the element IDs of a tab and its panel.
func notionTabIDs(base string, index int) (string, string) {
	suffix := strconv.Itoa(index)
	return base + "-tab-" + suffix, base + "-panel-" + suffix
}

func renderTransclusionReference(out *strings.Builder, rm recordMap, blk block, input RenderInput, depth int) {
	pointer := pointerID(blk.Format["transclusion_reference_pointer"])
	container, ok := rm.Block[pointer]
	if !ok || len(container.Content) == 0 {
		out.WriteString(`<div class="notion-synced-block"></div>`)
		return
	}
	out.WriteString(`<div class="notion-synced-block">`)
	renderBlockList(out, rm, container.Content, input, depth+1)
	out.WriteString(`</div>`)
}

func headingAnchor(id string) string {
	token := elementIDToken(id)
	if token == "" {
		return ""
	}
	return "notion-" + token
}

// elementIDToken returns the part of an element ID that names a block: its ID
// without hyphens. An ID of Notion has only letters and digits. Anything else
// in its place is dropped, so that a record map cannot write an ID with spaces,
// which aria-labelledby and aria-controls read as several IDs of the host page.
func elementIDToken(id string) string {
	compact := strings.ReplaceAll(NormalizeID(id), "-", "")
	keep := func(ch byte) bool {
		return ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_'
	}
	clean := len(compact) <= maxElementIDToken
	for i := 0; clean && i < len(compact); i++ {
		clean = keep(compact[i])
	}
	if clean {
		return compact
	}
	token := make([]byte, 0, maxElementIDToken)
	for i := 0; i < len(compact) && len(token) < maxElementIDToken; i++ {
		if keep(compact[i]) {
			token = append(token, compact[i])
		}
	}
	return string(token)
}

const maxElementIDToken = 64

func renderCode(out *strings.Builder, rm recordMap, blk block, input RenderInput) {
	code := strings.TrimRight(untrimmedText(blk.Properties["title"]), "\r\n")
	languageLabel := plainText(blk.Properties["language"])
	if languageLabel == "" {
		languageLabel, _ = blk.Format["code_language"].(string)
	}
	language := codeLanguageToken(languageLabel)
	languageDisplay := codeLanguageDisplayLabel(languageLabel)
	if boolValue(blk.Format["code_wrap"]) {
		out.WriteString(`<div class="notion-code notion-code--wrap">`)
	} else {
		out.WriteString(`<div class="notion-code">`)
	}
	out.WriteString(`<div class="notion-code__bar">`)
	if languageDisplay != "" {
		out.WriteString(`<span class="notion-code__language">`)
		out.WriteString(html.EscapeString(languageDisplay))
		out.WriteString(`</span>`)
	}
	out.WriteString(`<button type="button" class="notion-code__copy" data-copy-code data-copy-success="`)
	out.WriteString(html.EscapeString(input.t("notion.copied", "Copied")))
	out.WriteString(`" data-copy-prompt="`)
	out.WriteString(html.EscapeString(input.t("notion.copy_code", "Copy code")))
	out.WriteString(`">`)
	out.WriteString(html.EscapeString(input.t("notion.copy", "Copy")))
	out.WriteString(`</button>`)
	out.WriteString(`</div>`)
	// Code is emitted as a plain, escaped <pre><code> with a language-* class.
	// Syntax coloring is left to the caller's stylesheet or a client-side
	// highlighter (e.g. Prism.js), which keeps this library dependency-free.
	out.WriteString(`<pre` + scrollRegion(input.t("notion.code", "Code")) + `><code`)
	if language != "" {
		out.WriteString(` class="language-`)
		out.WriteString(html.EscapeString(language))
		out.WriteString(`"`)
	}
	out.WriteString(`>`)
	out.WriteString(html.EscapeString(code))
	out.WriteString(`</code></pre>`)
	if caption := richTextWithResolver(blk.Properties["caption"], notionMentionResolver(rm, input)); caption != "" {
		out.WriteString(`<div class="notion-code__caption">`)
		out.WriteString(caption)
		out.WriteString(`</div>`)
	}
	out.WriteString(`</div>`)
}

func codeLanguageToken(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "c#":
		return "csharp"
	case "c++":
		return "cpp"
	case "f#":
		return "fsharp"
	case "plain text":
		return "plaintext"
	case "objective-c", "objective c":
		return "objectivec"
	case "java/c/c++/c#":
		return "clike"
	case "shell":
		return "bash"
	case "vb.net":
		return "vbnet"
	case "visual basic":
		return "visual-basic"
	case "dockerfile":
		return "docker"
	case "webassembly":
		return "wasm"
	case "assembly":
		return "nasm"
	}
	return sanitizeClassToken(label)
}

func codeLanguageDisplayLabel(label string) string {
	label = strings.Join(strings.Fields(strings.TrimSpace(label)), " ")
	runes := []rune(label)
	if len(runes) > 64 {
		label = string(runes[:64])
	}
	return label
}

func renderEquation(out *strings.Builder, blk block) {
	equation := equationText(firstNonNil(blk.Properties["equation"], blk.Properties["title"]))
	if equation == "" {
		return
	}
	escaped := html.EscapeString(equation)
	out.WriteString(`<div class="notion-equation" role="math" tabindex="0" data-tex="`)
	out.WriteString(escaped)
	out.WriteString(`">`)
	out.WriteString(escaped)
	out.WriteString(`</div>`)
}

// renderTableOfContents writes the page's heading outline. The outline is
// built once per RenderPage call and reused by every table_of_contents block,
// and it skips headings deeper than the renderer's depth cap, which are never
// rendered and so have no anchor.
func renderTableOfContents(out *strings.Builder, rm recordMap, blk block, input RenderInput) {
	var toc string
	if rm.state != nil && rm.state.tocBuilt {
		toc = rm.state.tocHTML
	} else {
		toc = tableOfContentsHTML(rm, input)
		if rm.state != nil {
			rm.state.tocBuilt = true
			rm.state.tocHTML = toc
		}
	}
	if toc == "" || !rm.charge(len(toc)) {
		return
	}
	out.WriteString("<nav" + blockClassAttr(blk, "notion-toc") + attr("aria-label", input.t("notion.toc", "Table of contents")) + ">")
	out.WriteString(toc)
	out.WriteString("</nav>")
}

func tableOfContentsHTML(rm recordMap, input RenderInput) string {
	root, ok := rm.Block[NormalizeID(input.PageID)]
	if !ok {
		return ""
	}
	type item struct {
		level int
		id    string
		title string
	}
	items := make([]item, 0)
	seen := map[string]struct{}{}
	var walk func([]string, int)
	walk = func(ids []string, depth int) {
		if depth > maxRenderDepth {
			return
		}
		for _, rawID := range ids {
			if !rm.charge(8 + len(rawID)) {
				return
			}
			id := NormalizeID(rawID)
			// Guard against block-content cycles and blocks shared by
			// several parents.
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			blk, ok := rm.Block[id]
			if !ok || input.hideChildren(blk.Type) {
				continue
			}
			switch blk.Type {
			case "header", "sub_header", "sub_sub_header", "header_4":
				if !rm.spendWork(blk.titleBytes + len(blk.ID)) {
					return
				}
				title := headingText(blk, rm, input)
				if title != "" {
					items = append(items, item{level: notionHeadingLevel(blk.Type), id: headingAnchor(blk.ID), title: title})
				}
			case "page", "collection_view_page", "collection_view", "quote":
				// Notion includes headings nested in containers such as
				// callouts, toggles, and columns, but excludes quote contents
				// from the table of contents.
				continue
			case "tab":
				// A tab block renders each tab's content one level down; the
				// tabs themselves are not a rendered level.
				for _, tabID := range blk.Content {
					if !rm.charge(8 + len(tabID)) {
						return
					}
					if tab, ok := rm.readBlock(NormalizeID(tabID)); ok {
						walk(tab.Content, depth+1)
					}
				}
				continue
			}
			walk(blk.Content, depth+1)
		}
	}
	walk(root.Content, 0)
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<ol>`)
	var levels []int
	for _, item := range items {
		if !rm.charge(len(item.title)) {
			return ""
		}
		b.WriteString(`<li class="notion-toc__item notion-toc__item--level-`)
		for len(levels) > 0 && levels[len(levels)-1] >= item.level {
			levels = levels[:len(levels)-1]
		}
		levels = append(levels, item.level)
		// Page titles are level 1, so the outermost heading is level 2.
		b.WriteString(strconv.Itoa(len(levels) + 1))
		b.WriteString(`"><a`)
		b.WriteString(attr("href", "#"+item.id))
		b.WriteString(`>`)
		b.WriteString(html.EscapeString(item.title))
		b.WriteString(`</a></li>`)
	}
	b.WriteString(`</ol>`)
	return b.String()
}

var headingTags = regexp.MustCompile(`<[^>]+>`)

func headingText(blk block, rm recordMap, input RenderInput) string {
	rendered := richTextWithResolver(blk.Properties["title"], notionMentionResolver(rm, input))
	text := headingTags.ReplaceAllString(strings.ReplaceAll(rendered, "<br>", " "), "")
	return strings.TrimSpace(html.UnescapeString(text))
}

func renderCaptionOrLabel(out *strings.Builder, rm recordMap, blk block, input RenderInput, labelHTML string) {
	if caption := richTextWithResolver(blk.Properties["caption"], notionMentionResolver(rm, input)); caption != "" {
		out.WriteString(`<figcaption>`)
		out.WriteString(caption)
		out.WriteString(`</figcaption>`)
		return
	}
	if strings.TrimSpace(labelHTML) == "" {
		return
	}
	out.WriteString(`<figcaption>`)
	out.WriteString(labelHTML)
	out.WriteString(`</figcaption>`)
}
