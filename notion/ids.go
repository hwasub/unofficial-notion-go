package notion

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strings"
)

func pointerID(value any) string {
	if id, ok := value.(string); ok {
		return NormalizeID(id)
	}
	data, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	id, _ := data["id"].(string)
	return NormalizeID(id)
}

func todoChecked(blk block) bool {
	if checked, ok := blk.Format["checked"].(bool); ok {
		return checked
	}
	value := strings.ToLower(strings.TrimSpace(plainText(blk.Properties["checked"])))
	return value == "yes" || value == "true" || value == "checked" || value == "1"
}

func notionPageHrefForInput(input RenderInput, pageID string) string {
	pageID = NormalizeID(pageID)
	if pageID == "" {
		return ""
	}
	if rawURL, ok := input.PageURLs[pageID]; ok {
		if href := safeURL(rawURL); href != "" && !isNotionAssetURL(href) {
			return href
		}
	}
	storedPath, ok := input.PagePaths[pageID]
	if !ok {
		return ""
	}
	storedPath = strings.Trim(strings.TrimSpace(storedPath), "/")
	if storedPath != "" {
		if pathID := NormalizeID(storedPath); IsNormalizedID(pathID) {
			return notionPagePathHref(input.ResourceSlug, pathID)
		}
		return notionPagePathHref(input.ResourceSlug, pageID)
	}
	return notionPagePathHref(input.ResourceSlug, storedPath)
}

func notionPagePathHref(resourceSlug string, storedPath string) string {
	resourceSlug = strings.TrimSpace(resourceSlug)
	if resourceSlug == "" {
		return ""
	}
	href := "/" + url.PathEscape(resourceSlug)
	storedPath = strings.Trim(strings.TrimSpace(storedPath), "/")
	if storedPath != "" {
		href += "/" + url.PathEscape(storedPath)
	}
	return href
}

// maxPageLinkBytes is the longest link that is searched for the ID of a page.
// Links to pages of Notion have some hundred bytes.
const maxPageLinkBytes = 2048

func notionPageIDFromLink(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxPageLinkBytes || strings.HasPrefix(raw, "//") {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if parsed.IsAbs() {
		if !isNotionPageLinkHost(parsed.Hostname()) {
			return "", false
		}
	} else if !strings.HasPrefix(raw, "/") {
		return "", false
	}
	if id, ok := normalizedPageID(parsed.Query().Get("p")); ok {
		return id, true
	}
	return notionPageIDFromPath(parsed.Path)
}

// notionLinkFragmentAnchor returns the heading anchor ("notion-<id>") for the
// in-page fragment of a Notion link URL, or "" when the URL carries no Notion
// block fragment. The returned anchor matches the id emitted by headingAnchor,
// so links to a heading within the page resolve to the right element.
func notionLinkFragmentAnchor(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	frag := strings.TrimSpace(parsed.Fragment)
	if frag == "" {
		return ""
	}
	if _, ok := normalizedPageID(frag); !ok {
		return ""
	}
	return headingAnchor(frag)
}

func isNotionPageLinkHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || host == "file.notion.so" {
		return false
	}
	return host == "notion.so" || host == "www.notion.so" || host == "app.notion.com" || host == "www.notion.com" ||
		host == "notion.site" ||
		strings.HasSuffix(host, ".notion.so") || strings.HasSuffix(host, ".notion.site")
}

func notionPageIDFromPath(pathValue string) (string, bool) {
	segments := strings.Split(pathValue, "/")
	for i := len(segments) - 1; i >= 0; i-- {
		segment, err := url.PathUnescape(strings.TrimSpace(segments[i]))
		if err != nil || segment == "" {
			continue
		}
		if pageID, ok := normalizedPageID(segment); ok {
			return pageID, true
		}
		if pageID, ok := notionPageIDSuffix(segment); ok {
			return pageID, true
		}
	}
	return "", false
}

func notionPageIDSuffix(segment string) (string, bool) {
	for i := len(segment) - 36; i >= 0; i-- {
		if window := segment[i : i+36]; isHyphenatedIDText(window) {
			if pageID, ok := normalizedPageID(window); ok {
				return pageID, true
			}
		}
	}
	compact := strings.ToLower(segment)
	run := 0
	for i := len(compact) - 1; i >= 0; i-- {
		if ch := compact[i]; (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') {
			run++
		} else {
			run = 0
		}
		if run >= 32 {
			if pageID, ok := normalizedPageID(compact[i : i+32]); ok {
				return pageID, true
			}
		}
	}
	return "", false
}

// isHyphenatedIDText reports whether value is 32 hexadecimal digits and any
// number of hyphens, with space around them: what normalizedPageID accepts.
// It allocates nothing, so every position of a link can be tried.
func isHyphenatedIDText(value string) bool {
	value = strings.TrimSpace(value)
	digits := 0
	for i := 0; i < len(value); i++ {
		switch ch := value[i]; {
		case (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F'):
			digits++
		case ch != '-':
			return false
		}
	}
	return digits == 32
}

func firstText(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return html.EscapeString(fallback)
	}
	return value
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

// firstNonBlank returns the first value that is not empty or whitespace.
func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func intValue(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	default:
		return 0
	}
}

func numberValue(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	default:
		return 0, false
	}
}

func boolValue(value any) bool {
	v, ok := value.(bool)
	return ok && v
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	if value, ok := value.(string); ok {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// NormalizeID canonicalizes a Notion block or page identifier to the hyphenated
// 8-4-4-4-12 UUID form: it trims and lowercases the input, removes every
// hyphen, and, when exactly 32 characters remain, reinserts hyphens at the
// UUID positions. It does not check for hex digits. Other values are returned
// trimmed, lowercased, and without hyphens. Record maps keyed by
// ingest.NormalizeRecordMap use the same form for UUIDs.
func NormalizeID(value string) string {
	if canonicalID(value) {
		return value
	}
	value = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "-", ""))
	if len(value) != 32 {
		return strings.TrimSpace(value)
	}
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:]
}

// IsNormalizedID reports whether value is a canonical hyphenated 8-4-4-4-12
// UUID consisting solely of lowercase hex digits and hyphens in the expected
// positions, the form produced by NormalizeID.
func IsNormalizedID(value string) bool {
	return canonicalID(strings.ToLower(strings.TrimSpace(value)))
}

func canonicalID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, ch := range value {
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
				return false
			}
		}
	}
	return true
}

func normalizedPageID(value string) (string, bool) {
	id := NormalizeID(value)
	if !IsNormalizedID(id) {
		return "", false
	}
	return id, true
}
