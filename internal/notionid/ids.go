// Package notionid normalizes Notion page and block identifiers across the
// several shapes Notion uses: hyphenated UUIDs, 32-character compact IDs,
// full page URLs, and pasted path fragments. It provides helpers to parse,
// hyphenate, and compact those identifiers into canonical forms.
package notionid

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	compactIDExpr = `[0-9a-f]{32}`
	uuidExpr      = `[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`
)

var (
	compactIDPattern = regexp.MustCompile("^" + compactIDExpr + "$")
	pageIDPattern    = regexp.MustCompile(`\b(?:` + compactIDExpr + `|(?i:` + uuidExpr + `))\b`)
	apiCompactIDRe   = regexp.MustCompile(`\b(` + compactIDExpr + `)\b`)
	apiUUIDRe        = regexp.MustCompile(`\b(` + uuidExpr + `)\b`)
)

// MaxLen is the longest text that is taken for an ID. IDs of Notion have 32 or
// 36 characters. Longer text in the place of an ID comes from a broken or
// hostile record map, and code that repeats an ID for every file or view would
// multiply it.
const MaxLen = 64

// Short returns value when it may be an ID, and the empty string when it is
// longer than MaxLen.
func Short(value string) string {
	if len(value) > MaxLen {
		return ""
	}
	return value
}

// CompactID returns value as a lowercase 32-character ID with all hyphens
// removed. It returns the empty string when value is nil.
func CompactID(value any) string {
	if value == nil {
		return ""
	}
	return strings.ReplaceAll(strings.ToLower(fmt.Sprint(value)), "-", "")
}

// HyphenatePageID converts value into a hyphenated lowercase UUID. It returns
// the empty string when value is not a valid 32-character compact ID.
func HyphenatePageID(value any) string {
	if text, ok := value.(string); ok && isCanonicalUUID(text) {
		return text
	}
	id := CompactID(value)
	if !compactIDPattern.MatchString(id) {
		return ""
	}
	return id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
}

// isCanonicalUUID reports whether value is a hyphenated lowercase UUID, the form
// nearly every ID of a record map already has.
func isCanonicalUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i := range len(value) {
		switch ch := value[i]; i {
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

// ParsePageID accepts UUIDs, compact IDs, Notion URLs, and pasted path
// fragments, returning a hyphenated lowercase UUID.
func ParsePageID(input any) string {
	value := strings.TrimSpace(fmt.Sprint(input))
	if value == "" || value == "<nil>" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	matches := pageIDPattern.FindAllString(parsed.Path, -1)
	if len(matches) == 0 {
		return ""
	}
	return HyphenatePageID(matches[len(matches)-1])
}

// NormalizeBlockID returns value as a hyphenated lowercase UUID when it parses
// as one, and otherwise falls back to its plain string representation (the
// empty string when value is nil).
func NormalizeBlockID(value any) string {
	if id := HyphenatePageID(value); id != "" {
		return id
	}
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// IsNormalizedID reports whether value is already a hyphenated lowercase UUID,
// meaning it is unchanged by HyphenatePageID.
func IsNormalizedID(value string) bool {
	return HyphenatePageID(value) == value
}

// UUIDToID returns uuid with all hyphens removed, yielding a compact ID.
func UUIDToID(uuid string) string {
	return strings.ReplaceAll(uuid, "-", "")
}

// ParsePageIDForAPI extracts the first ID found in id (after stripping any
// query string) and returns it in hyphenated UUID form when uuid is true or in
// compact form otherwise. It returns the empty string when no ID is found.
func ParsePageIDForAPI(id string, uuid bool) string {
	id = strings.Split(id, "?")[0]
	if id == "" {
		return ""
	}
	if match := apiCompactIDRe.FindStringSubmatch(id); len(match) == 2 {
		if uuid {
			return HyphenatePageID(match[1])
		}
		return match[1]
	}
	if match := apiUUIDRe.FindStringSubmatch(id); len(match) == 2 {
		if uuid {
			return strings.ToLower(match[1])
		}
		return strings.ReplaceAll(strings.ToLower(match[1]), "-", "")
	}
	return ""
}
