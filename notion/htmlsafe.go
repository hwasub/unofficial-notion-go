package notion

import (
	"html"
	"regexp"
	"strings"
)

// escapeText escapes a plain-text string for safe embedding inside HTML text
// content or a double-quoted attribute value. It is the single, named sink for
// text-to-HTML escaping; routing every dynamic plain-text value through it keeps
// the escaping structural and easy to audit.
func escapeText(s string) string {
	return html.EscapeString(s)
}

// attr renders a single HTML attribute, escaping the value. It returns the
// attribute with a leading space (e.g. ` name="value"`) so it can be appended
// directly to an open tag without the caller managing separators.
//
// attr only HTML-escapes the value; it does NOT validate URL schemes. For
// href/src attributes the value must already be sanitized, for example by
// safeAuthorURL.
func attr(name, value string) string {
	return ` ` + name + `="` + html.EscapeString(value) + `"`
}

var linkTags = regexp.MustCompile(`</?a(?: [^>]*)?>`)

// withoutLinks keeps the contents of anchors in a renderer-generated label.
// Attribute values and author text have already been escaped.
func withoutLinks(label string) string {
	if !strings.Contains(label, "<a ") {
		return label
	}
	return linkTags.ReplaceAllString(label, "")
}

func scrollRegion(label string) string {
	return ` tabindex="0" role="region"` + attr("aria-label", label)
}
