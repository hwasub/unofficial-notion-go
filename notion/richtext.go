package notion

import (
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func richText(value any) string {
	return richTextWithResolver(value, nil)
}

func richTextWithResolver(value any, resolver mentionResolver) string {
	return strings.TrimSpace(bodyRichText(value, resolver))
}

func bodyRichText(value any, resolver mentionResolver) string {
	if value == nil {
		return ""
	}
	raw, ok := value.([]any)
	if !ok {
		return html.EscapeString(strings.TrimSpace(fmt.Sprint(value)))
	}
	if len(raw) == 1 {
		return decoratedPart(raw[0], resolver)
	}
	var b strings.Builder
	for _, part := range raw {
		b.WriteString(decoratedPart(part, resolver))
	}
	return b.String()
}

func decoratedPart(part any, resolver mentionResolver) string {
	arr, ok := part.([]any)
	if !ok || len(arr) == 0 || notionrecordmap.Suggested(arr) {
		return ""
	}
	text, _ := arr[0].(string)
	escaped := escapeRichTextText(text)
	if len(arr) > 1 {
		marks, _ := arr[1].([]any)
		if len(marks) > 0 && marks[0] == "u" {
			marks = []any{marks}
		}
		return applyDecorations(escaped, text, marks, resolver)
	}
	return escaped
}

func plainText(value any) string {
	return strings.TrimSpace(untrimmedText(value))
}

func untrimmedText(value any) string {
	return notionrecordmap.DisplayText(value)
}

func rawPropertyText(value any) string {
	return strings.TrimSpace(notionrecordmap.UntrimmedText(value))
}

func escapeRichTextText(text string) string {
	return strings.ReplaceAll(html.EscapeString(text), "\n", "<br>")
}

// maxDecorations bounds the decorations read from one rich-text part. Each may
// copy the part's text; Notion writes a handful.
const maxDecorations = 32

func applyDecorations(text string, rawText string, decorations any, resolver mentionResolver) string {
	raw, ok := decorations.([]any)
	if !ok {
		return text
	}
	raw = raw[:min(len(raw), maxDecorations)]
	bold := false
	italic := false
	strike := false
	code := false
	underline := false
	highlight := ""
	textColor := ""
	href := ""
	for _, deco := range raw {
		item, ok := deco.([]any)
		if !ok || len(item) == 0 {
			continue
		}
		kind, _ := item[0].(string)
		switch kind {
		case "b":
			bold = true
		case "i":
			italic = true
		case "s":
			strike = true
		case "c":
			code = true
		case "_":
			underline = true
		case "u":
			text = notionMentionHTML("Person", rawText)
			if len(item) > 1 && resolver != nil {
				if rendered := resolver("u", item[1], rawText); rendered != "" {
					text = rendered
				}
			}
		case "p":
			text = resolvedMentionHTML(resolver, "p", item, rawText, "Page")
		case "eoi":
			text = resolvedMentionHTML(resolver, "eoi", item, rawText, "External object")
		case "ce":
			if len(item) > 1 && resolver != nil {
				if rendered := resolver("ce", item[1], rawText); rendered != "" {
					text = rendered
				}
			}
		case "‣":
			if len(item) > 1 {
				if rendered := externalLinkMentionHTML(item[1], rawText); rendered != "" {
					text = rendered
				}
			}
		case "lm":
			if len(item) > 1 {
				if resolver != nil {
					if rendered := resolver("lm", item[1], rawText); rendered != "" {
						text = rendered
						continue
					}
				}
				if rendered := linkMentionHTMLValue(item[1], rawText, nil, nil); rendered != "" {
					text = rendered
				}
			}
		case "h":
			if len(item) > 1 {
				if color := notionColorClass(fmt.Sprint(item[1])); color != "" {
					// A "_background" color is a highlight (<mark>); a bare color
					// is a foreground text color (<span>).
					if strings.HasSuffix(color, "-background") {
						highlight = color
					} else {
						textColor = color
					}
				}
			}
		case "a":
			if len(item) > 1 {
				if value, ok := item[1].(string); ok {
					if resolver != nil {
						if internal := resolver("a", value, rawText); internal != "" {
							href = internal
							continue
						}
					}
					if safe := safeRichTextLinkURL(value); safe != "" {
						href = safe
					}
				}
			}
		case "d":
			if len(item) > 1 {
				rendered := ""
				if resolver != nil {
					rendered = resolver("d", item[1], rawText)
				}
				if rendered == "" {
					rendered = dateMentionHTML(inlineDate(item[1], englishDateLayouts))
				}
				if rendered != "" {
					text = rendered
				}
			}
		case "e":
			equation := ""
			if len(item) > 1 {
				equation, _ = item[1].(string)
			}
			if equation == "" && strings.TrimSpace(rawText) != "" && strings.TrimSpace(rawText) != "‣" {
				equation = rawText
			}

			if equation != "" {
				escapedEquation := html.EscapeString(equation)
				text = `<span class="notion-equation notion-equation--inline" role="math" data-tex="` + escapedEquation + `">` + escapedEquation + `</span>`
			}
		}
	}
	if code {
		text = "<code>" + text + "</code>"
	}
	if bold {
		text = "<strong>" + text + "</strong>"
	}
	if italic {
		text = "<em>" + text + "</em>"
	}
	if strike {
		text = "<s>" + text + "</s>"
	}
	if underline {
		text = `<span class="notion-underline">` + text + `</span>`
	}
	if textColor != "" {
		text = `<span class="notion-color--` + textColor + `">` + text + `</span>`
	}
	if highlight != "" {
		text = `<mark class="notion-highlight notion-color--` + highlight + `">` + text + `</mark>`
	}
	// Mention decorations such as "p", "‣", "lm", and "eoi" may already
	// produce a complete anchor. Notion sometimes stores a redundant "a"
	// decoration on the same rich-text part; wrapping the generated mention
	// would emit invalid nested anchors and break click/focus behavior.
	if href != "" && !strings.Contains(text, "<a") {
		text = `<a` + attr("href", href) + ` rel="noopener noreferrer">` + text + `</a>`
	}
	return text
}

func externalLinkMentionHTML(value any, rawText string) string {
	href, label := externalLinkMentionValue(value)
	return linkMentionHTML(href, firstNonBlank(mentionRawTextLabel(label), rawText))
}

func externalLinkMentionValue(value any) (string, string) {
	var href string
	var label string
	switch typed := value.(type) {
	case []any:
		if len(typed) > 0 {
			href = stringValue(typed[0])
		}
		if len(typed) > 1 {
			label = stringValue(typed[1])
		}
	case []string:
		if len(typed) > 0 {
			href = typed[0]
		}
		if len(typed) > 1 {
			label = typed[1]
		}
	case string:
		href = typed
	}
	return href, label
}

func linkMentionHTML(rawHref string, rawText string) string {
	href := safeRichTextLinkURL(rawHref)
	label := firstNonBlank(mentionRawTextLabel(rawText), linkHostLabel(href), "Link")
	if href == "" {
		return notionMentionHTML("Link", label)
	}
	return `<a class="notion-mention notion-mention--link"` + attr("href", href) + ` rel="noopener noreferrer">` + escapeText(label) + `</a>`
}

type linkMentionMetadata struct {
	Href     string
	Title    string
	IconURL  string
	Provider string
}

func linkMentionHTMLValue(value any, rawText string, input *RenderInput, rm *recordMap) string {
	if raw, ok := value.(string); ok {
		return linkMentionHTML(raw, rawText)
	}
	meta := linkMentionMetadataFromValue(value)
	if meta.Href == "" {
		return notionMentionHTML("Link", rawText)
	}
	href := safeRichTextLinkURL(meta.Href)
	label := firstNonBlank(mentionRawTextLabel(meta.Title), mentionRawTextLabel(rawText), linkHostLabel(href), mentionRawTextLabel(meta.Provider), "Link")
	if href == "" {
		return notionMentionHTML("Link", label)
	}
	provider := mentionRawTextLabel(meta.Provider)
	icon := safeMentionImageURL(meta.IconURL, input, rm)
	var b strings.Builder
	b.WriteString(`<span class="notion-link-mention"><a class="notion-link-mention__link"`)
	b.WriteString(attr("href", href))
	b.WriteString(` rel="noopener noreferrer">`)
	if icon != "" {
		b.WriteString(`<img class="notion-link-mention__icon"`)
		b.WriteString(attr("src", icon))
		b.WriteString(` loading="lazy" decoding="async" alt="">`)
	}
	if provider != "" {
		b.WriteString(`<span class="notion-link-mention__provider">`)
		b.WriteString(html.EscapeString(provider))
		b.WriteString(`</span>`)
	}
	b.WriteString(`<span class="notion-link-mention__title">`)
	b.WriteString(html.EscapeString(label))
	b.WriteString(`</span></a></span>`)
	return b.String()
}

func linkMentionMetadataFromValue(value any) linkMentionMetadata {
	data, ok := value.(map[string]any)
	if !ok {
		return linkMentionMetadata{}
	}
	return linkMentionMetadata{
		Href:     stringValue(firstNonNil(data["href"], data["url"])),
		Title:    stringValue(data["title"]),
		IconURL:  stringValue(firstNonNil(data["icon_url"], data["icon"])),
		Provider: stringValue(firstNonNil(data["link_provider"], data["provider"])),
	}
}

func safeMentionImageURL(raw string, input *RenderInput, rm *recordMap) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if input != nil {
		if local := input.mappedAssetURL(assetAliasURL(*input, raw)); local != "" {
			return local
		}
		if rm != nil {
			if src := unsafeNotionAssetURL(*input, *rm, raw); src != "" {
				return src
			}
		}
	}
	return safeExternalImageURL(raw)
}

func customEmojiHTML(id string, rawText string, rm recordMap, input RenderInput) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	src := rm.CustomEmojis[id]
	if !rm.spendWork(len(src)) {
		return ""
	}
	src = strings.TrimSpace(src)
	if src == "" {
		src = rm.CustomEmojis[NormalizeID(id)]
		if !rm.spendWork(len(src)) {
			return ""
		}
		src = strings.TrimSpace(src)
	}
	renderSrc := firstNonBlank(
		resolvedAssetAliasURL(input, rm, "custom_emoji:"+id),
		resolvedAssetAliasURL(input, rm, "custom_emoji:"+NormalizeID(id)),
		resolvedAssetAliasURL(input, rm, src),
		safeExternalImageURL(src),
	)
	if renderSrc == "" {
		return ""
	}
	alt := firstNonBlank(mentionRawTextLabel(rawText), "Custom emoji")
	return `<img class="notion-custom-emoji"` + attr("src", renderSrc) + ` loading="lazy" decoding="async"` + attr("alt", alt) + `>`
}

func resolvedMentionHTML(resolver mentionResolver, kind string, item []any, rawText string, fallback string) string {
	if resolver != nil && len(item) > 1 {
		if rendered := resolver(kind, item[1], rawText); rendered != "" {
			return rendered
		}
	}
	return notionMentionHTML(fallback, rawText)
}

func notionMentionResolver(rm recordMap, input RenderInput) mentionResolver {
	return rm.boundedMentions(func(kind string, value any, rawText string) string {
		switch kind {
		case "a":
			id := stringValue(value)
			anchor := notionLinkFragmentAnchor(id)
			pageID, ok := notionPageIDFromLink(id)
			if !ok {
				// Pure in-page fragment link ("#<blockid>") with no page path.
				if anchor != "" {
					return "#" + anchor
				}
				return ""
			}
			href := notionPageHrefForInput(input, pageID)
			if href == "" {
				// Target not in PagePaths; a same-page link still jumps via the
				// fragment alone.
				if anchor != "" && NormalizeID(pageID) == NormalizeID(input.PageID) {
					return "#" + anchor
				}
				return ""
			}
			if anchor != "" {
				return href + "#" + anchor
			}
			return href
		case "eoi":
			id := stringValue(value)
			blk, ok := rm.Block[NormalizeID(id)]
			if !ok || blk.Type != "external_object_instance" || !rm.spendWork(blk.objectBytes) {
				return ""
			}
			label := firstNonBlank(externalObjectTitle(blk), "External object")
			href := input.publicLink(externalObjectURL(blk))
			if href == "" {
				return `<span class="notion-mention">` + html.EscapeString(label) + `</span>`
			}
			return externalObjectMentionHTML(blk, href, rawText)
		case "p":
			id := stringValue(value)
			pageID, ok := normalizedPageID(id)
			if !ok {
				return ""
			}
			page, _ := rm.readPage(pageID)
			label := firstNonBlank(plainText(pageTitleValue(rm, page)), mentionRawTextLabel(rawText), "Page")
			icon := pageIconHTML(rm, page, input)
			if href := notionPageHrefForInput(input, pageID); href != "" {
				return `<a class="notion-mention notion-mention--page"` + attr("href", href) + `>` + icon + escapeText(label) + `</a>`
			}
			return `<span class="notion-mention">` + icon + html.EscapeString(label) + `</span>`
		case "lm":
			return linkMentionHTMLValue(value, rawText, &input, &rm)
		case "ce":
			return customEmojiHTML(stringValue(value), rawText, rm, input)
		case "u":
			return userMentionHTML(rm, value, rawText, input)
		case "d":
			return dateMentionHTML(inlineDate(value, rm.dateLayouts(input)))
		default:
			return ""
		}
	})
}

// boundedMentions stops resolving mentions once their total size passes what
// one page may hold. A mention of a few bytes can name a record with a very
// long title, and one block can hold any number of them.
func (rm recordMap) boundedMentions(resolve mentionResolver) mentionResolver {
	return func(kind string, value any, rawText string) string {
		if !rm.withinOutput() {
			return ""
		}
		rendered := resolve(kind, value, rawText)
		rm.spendExpansion(len(rendered))
		return rendered
	}
}

func linkedTitleMentionResolver(rm recordMap, input RenderInput) mentionResolver {
	return rm.boundedMentions(func(kind string, value any, rawText string) string {
		switch kind {
		case "u":
			return userMentionHTML(rm, value, rawText, input)
		case "d":
			return dateMentionHTML(inlineDate(value, rm.dateLayouts(input)))
		case "ce":
			return customEmojiHTML(stringValue(value), rawText, rm, input)
		default:
			return ""
		}
	})
}

// userMentionHTML renders a user mention with the user's display name, or with
// the mention's own text when the user record is unavailable.
func userMentionHTML(rm recordMap, value any, rawText string, input RenderInput) string {
	return personMentionHTML(firstNonBlank(rm.userName(value), rawText), input)
}

func personMentionHTML(name string, input RenderInput) string {
	return notionMentionHTML("Person", firstNonBlank(mentionRawTextLabel(name), input.t("notion.person", "Person")))
}

func (rm recordMap) userName(id any) string {
	name := rm.NotionUser[NormalizeID(stringValue(id))].Name
	if !rm.spendWork(len(name)) {
		return ""
	}
	return strings.TrimSpace(name)
}

func externalObjectMentionHTML(blk block, href string, rawText string) string {
	provider := externalObjectProvider(blk, href)
	label := firstNonBlank(mentionRawTextLabel(rawText), externalObjectTitle(blk), provider.DefaultTitle)
	owner := externalObjectOwner(blk)
	var b strings.Builder
	b.WriteString(`<a class="notion-external-object-mention notion-external-object-mention--`)
	b.WriteString(html.EscapeString(provider.Class))
	b.WriteString(`"`)
	b.WriteString(attr("href", href))
	b.WriteString(` rel="noopener noreferrer"><span class="notion-external-object-mention__mark" aria-hidden="true">`)
	b.WriteString(html.EscapeString(provider.Mark))
	b.WriteString(`</span><span class="notion-external-object-mention__title">`)
	b.WriteString(html.EscapeString(label))
	b.WriteString(`</span>`)
	if owner != "" {
		b.WriteString(`<span class="notion-external-object-mention__meta">`)
		b.WriteString(html.EscapeString(owner))
		b.WriteString(`</span>`)
	}
	b.WriteString(`</a>`)
	return b.String()
}

func mentionRawTextLabel(rawText string) string {
	label := strings.TrimSpace(rawText)
	if label == "" || label == "‣" {
		return ""
	}
	return label
}

func externalObjectURL(blk block) string {
	return safeAuthorURL(firstNonBlank(
		stringValue(blk.Format["original_url"]),
		stringValue(blk.Format["uri"]),
		blockSource(blk),
	))
}

func externalObjectIsGitHub(blk block, href string) bool {
	domain := strings.TrimPrefix(strings.ToLower(stringValue(blk.Format["domain"])), "www.")
	if domain != "" && domain != "github.com" {
		return false
	}
	parsed, err := url.Parse(href)
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	return host == "github.com"
}

type externalObjectProviderInfo struct {
	Class        string
	Label        string
	Mark         string
	DefaultTitle string
}

func externalObjectProvider(blk block, href string) externalObjectProviderInfo {
	if externalObjectIsGitHub(blk, href) {
		return externalObjectProviderInfo{
			Class:        "github",
			Label:        "GitHub",
			Mark:         "GH",
			DefaultTitle: "GitHub item",
		}
	}
	label := firstNonBlank(linkHostLabel(href), "External")
	class := sanitizeClassToken(strings.ReplaceAll(label, ".", "-"))
	if class == "" {
		class = "external"
	}
	return externalObjectProviderInfo{
		Class:        class,
		Label:        label,
		Mark:         strings.ToUpper(class[:min(2, len(class))]),
		DefaultTitle: "External object",
	}
}

func externalObjectTitle(blk block) string {
	return externalObjectAttributeText(blk, "title", "name")
}

func externalObjectOwner(blk block) string {
	owner := externalObjectAttributeText(blk, "owner")
	if owner == "" {
		return ""
	}
	if parsed, err := url.Parse(owner); err == nil && parsed.Host != "" {
		segments := pathSegments(parsed.Path)
		if len(segments) > 0 {
			return segments[len(segments)-1]
		}
	}
	return owner
}

func externalObjectUpdatedAt(blk block, layouts dateLayouts) string {
	for _, raw := range externalObjectAttributeValues(blk, "updated_at") {
		if label, _ := formatDateMention(raw, layouts); label != "" {
			return label
		}
		if label := stringValue(raw); label != "" {
			return label
		}
	}
	return ""
}

func externalObjectVisualURL(input RenderInput, rm recordMap, blk block) string {
	if src := resolvedAssetURL(input, rm, blk.ID, "avatar_url", ""); src != "" {
		return src
	}
	if src := resolvedAssetURL(input, rm, blk.ID, "icon", externalObjectIconRawURL(blk)); src != "" {
		return src
	}
	return externalObjectIconURL(blk)
}

func externalObjectIconRawURL(blk block) string {
	for _, raw := range externalObjectAttributes(blk) {
		attr, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := strings.ToLower(stringValue(attr["id"]))
		mimeType := strings.ToLower(stringValue(attr["mimeType"]))
		formatType := ""
		if format, ok := attr["format"].(map[string]any); ok {
			formatType = strings.ToLower(stringValue(format["type"]))
		}
		if id != "avatar_url" && formatType != "icon" && !strings.HasPrefix(mimeType, "image/") {
			continue
		}
		values, ok := attr["values"].([]any)
		if !ok || len(values) == 0 {
			continue
		}
		return stringValue(values[0])
	}
	return ""
}

func externalObjectIconURL(blk block) string {
	if src := safeExternalImageURL(externalObjectIconRawURL(blk)); src != "" {
		return src
	}
	return ""
}

func externalObjectAttributeText(blk block, keys ...string) string {
	for _, raw := range externalObjectAttributeValues(blk, keys...) {
		if label, _ := formatDateMention(raw, englishDateLayouts); label != "" {
			return label
		}
		if label := stringValue(raw); label != "" {
			return label
		}
	}
	return ""
}

func externalObjectAttributeValues(blk block, keys ...string) []any {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "" {
			keySet[key] = struct{}{}
		}
	}
	for _, raw := range externalObjectAttributes(blk) {
		attr, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := strings.ToLower(stringValue(attr["id"]))
		name := strings.ToLower(stringValue(attr["name"]))
		if _, ok := keySet[id]; !ok {
			if _, ok := keySet[name]; !ok {
				continue
			}
		}
		values, ok := attr["values"].([]any)
		if !ok || len(values) == 0 {
			return nil
		}
		return values
	}
	return nil
}

func externalObjectAttributes(blk block) []any {
	attrs, ok := blk.Format["attributes"].([]any)
	if !ok {
		return nil
	}
	return attrs
}

func equationText(value any) string {
	raw, ok := value.([]any)
	if !ok {
		text, _ := value.(string)
		return text
	}
	var fallback strings.Builder
	for _, part := range raw {
		arr, ok := part.([]any)
		if !ok || len(arr) == 0 || notionrecordmap.Suggested(arr) {
			continue
		}
		if text, ok := arr[0].(string); ok {
			fallback.WriteString(text)
		}
		if len(arr) < 2 {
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
			if kind != "e" {
				continue
			}
			if equation, _ := item[1].(string); equation != "" {
				return equation
			}
		}
	}
	return fallback.String()
}

func notionMentionHTML(fallback string, rawText string) string {
	label := strings.TrimSpace(rawText)
	if label == "" || label == "‣" {
		label = fallback
	}
	if fallback == "Person" && !strings.HasPrefix(label, "@") {
		label = "@" + label
	}
	return `<span class="notion-mention">` + html.EscapeString(label) + `</span>`
}

func notionColorClass(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	background := strings.HasSuffix(value, "_background")
	base := strings.TrimSuffix(value, "_background")
	switch base {
	case "gray", "brown", "orange", "yellow", "green", "blue", "purple", "pink", "red", "teal":
		if background {
			return base + "-background"
		}
		return base
	default:
		return ""
	}
}

func notionBlockColorClass(blk block) string {
	color, _ := blk.Format["block_color"].(string)
	color = strings.ToLower(strings.TrimSpace(color))
	if color == "" || color == "default" {
		return ""
	}
	background := strings.HasSuffix(color, "_background")
	base := notionColorClass(strings.TrimSuffix(color, "_background"))
	if base == "" {
		return ""
	}
	if background {
		return "notion-color--" + base + "-background"
	}
	return "notion-color--" + base
}

func sanitizeClassToken(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, ch := range value {
		switch {
		case ch >= 'a' && ch <= 'z':
			b.WriteRune(ch)
		case ch >= '0' && ch <= '9':
			b.WriteRune(ch)
		case ch == '-' || ch == '_' || ch == '+':
			b.WriteRune(ch)
		case ch == ' ':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_+")
}

// Preserve the exact upload key before blockSource escapes the URL.
func uploadSource(blk block) string {
	if source := rawPropertyText(blk.Properties["source"]); isNotionAssetURL(source) {
		return source
	}
	return blockSource(blk)
}

func blockSource(blk block) string {
	for _, value := range []string{
		rawPropertyText(blk.Properties["source"]),
		rawPropertyText(blk.Properties["link"]),
		stringValue(blk.Format["source"]),
		stringValue(blk.Format["display_source"]),
		stringValue(blk.Format["original_url"]),
		stringValue(blk.Format["uri"]),
		formatNestedString(blk.Format["drive_properties"], "url"),
	} {
		if safe := safeAuthorURL(value); safe != "" {
			return safe
		}
	}
	return ""
}

func formatNestedString(value any, key string) string {
	data, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	return stringValue(data[key])
}
