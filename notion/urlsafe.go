package notion

import (
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/hwasub/unofficial-notion-go/internal/notionasset"
)

func safeButtonURL(raw string) string {
	href := safeAuthorURL(raw)
	if href == "" || isNotionAssetURL(href) {
		return ""
	}
	return href
}

func assetURL(input RenderInput, blockID string, role string) string {
	normalized := NormalizeID(blockID)
	keys := []string{
		normalized + ":" + role,
		strings.ReplaceAll(normalized, "-", "") + ":" + role,
	}
	if role == "cover" {
		keys = append(keys, normalized, strings.ReplaceAll(normalized, "-", ""))
	}
	for _, key := range keys {
		if value := input.AssetURLs[key]; strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func assetSourceURL(input RenderInput, blockID string, source string) string {
	return firstNonBlank(assetAliasURL(input, blockID), assetAliasURL(input, source))
}

func resolvedAssetURL(input RenderInput, rm recordMap, blockID string, role string, source string) string {
	if local := input.mappedAssetURL(assetURL(input, blockID, role)); local != "" {
		return local
	}
	if local := input.mappedAssetURL(assetAliasURL(input, source)); local != "" {
		return local
	}
	keys := assetBlockKeys(blockID, role)
	keys = append(keys, source)
	return unsafeNotionAssetURL(input, rm, keys...)
}

func resolvedAssetSourceURL(input RenderInput, rm recordMap, blockID string, source string) string {
	if local := input.mappedAssetURL(assetSourceURL(input, blockID, source)); local != "" {
		return local
	}
	keys := assetBlockKeys(blockID, "")
	keys = append(keys, source)
	return unsafeNotionAssetURL(input, rm, keys...)
}

func resolvedAssetAliasURL(input RenderInput, rm recordMap, keys ...string) string {
	for _, key := range keys {
		if local := input.mappedAssetURL(assetAliasURL(input, key)); local != "" {
			return local
		}
	}
	return unsafeNotionAssetURL(input, rm, keys...)
}

func assetAliasURL(input RenderInput, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if value := input.AssetURLs[key]; strings.TrimSpace(value) != "" {
		return value
	}
	if source := notionasset.Source(key); source != "" {
		if value := input.AssetURLs[source]; value != "" {
			return value
		}
	}
	// Notion stores its own icons and covers as paths.
	if path, ok := strings.CutPrefix(key, notionasset.Origin); ok {
		if value := input.AssetURLs[path]; value != "" {
			return value
		}
	}
	alias := assetCanonicalSourceAlias(key)
	if alias == "" || alias == key {
		return ""
	}
	return input.AssetURLs[alias]
}

func assetCanonicalSourceAlias(value string) string {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

func assetBlockKeys(blockID string, role string) []string {
	normalized := NormalizeID(blockID)
	compact := strings.ReplaceAll(normalized, "-", "")
	keys := []string{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			keys = append(keys, value)
		}
	}
	if role != "" {
		add(normalized + ":" + role)
		add(compact + ":" + role)
	}
	if role == "" || role == "cover" {
		add(normalized)
		add(compact)
	}
	return keys
}

func unsafeNotionAssetURL(input RenderInput, rm recordMap, keys ...string) string {
	if !input.UnsafeRenderNotionSignedURLs {
		return ""
	}
	aliases := assetLookupAliases(keys...)
	for _, key := range aliases {
		if !rm.spendWork(len(rm.SignedURLs[key])) {
			return ""
		}
		if src := safeNotionHostedURL(rm.SignedURLs[key]); src != "" {
			return src
		}
	}
	for _, key := range aliases {
		if src := safeNotionHostedURL(key); src != "" {
			return src
		}
	}
	return ""
}

func assetLookupAliases(keys ...string) []string {
	out := []string{}
	seen := map[string]struct{}{}
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	for _, key := range keys {
		add(key)
		add(assetCanonicalSourceAlias(key))
	}
	return out
}

var exportedAsset = regexp.MustCompile(`^assets/[a-zA-Z0-9_-][a-zA-Z0-9._-]*$`)

func safeMappedURL(raw string) string {
	if exportedAsset.MatchString(raw) {
		return raw
	}
	return safeURL(raw)
}

func (input RenderInput) mappedAssetURL(raw string) string {
	src := safeMappedURL(raw)
	if !input.UnsafeRenderNotionSignedURLs && signedAsset(src) {
		return ""
	}
	return src
}

func safeNotionHostedURL(raw string) string {
	src := safeURL(raw)
	if src == "" || !isNotionHostedURL(src) {
		return ""
	}
	return src
}

func safeExternalImageURL(raw string) string {
	src := safeURL(raw)
	if src == "" || isNotionHostedURL(src) {
		return ""
	}
	parsed, err := url.Parse(src)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return ""
	}
	return src
}

func isNotionHostedURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return isNotionAssetURL(raw) || notionasset.IsHost(host) || host == "notion.site" || strings.HasSuffix(host, ".notion.site")
}

func isNotionAssetURL(raw string) bool {
	if notionasset.IsAsset(raw) {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch host {
	case "file.notion.so", "file.notion.com", "img.notionusercontent.com", "secure.notion-static.com", "public.notion-static.com", "prod-files-secure.s3.us-west-2.amazonaws.com":
		return true
	case "s3.us-west-2.amazonaws.com", "s3-us-west-2.amazonaws.com":
		bucket, key, ok := strings.Cut(strings.TrimLeft(u.Path, "/"), "/")
		if !ok || key == "" || bucket == "secure.notion-static.com" || bucket == "prod-files-secure" || bucket == "public.notion-static.com" {
			return true
		}
		for k := range u.Query() {
			if strings.EqualFold(k, "X-Amz-Signature") {
				return true
			}
		}
	}
	return false
}

func pathSegments(value string) []string {
	value = strings.Trim(value, "/")
	if value == "" {
		return nil
	}
	parts := strings.Split(value, "/")
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			segments = append(segments, part)
		}
	}
	return segments
}

func linkHostLabel(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	return host
}

func externalPlayerURL(blk block) string {
	src := safeExternalImageURL(blockSource(blk))
	parsed, err := url.Parse(src)
	if err != nil || parsed.User != nil {
		return ""
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".mp4", ".m4v", ".webm", ".mov", ".ogv":
		if blk.Type == "video" {
			return src
		}
	case ".mp3", ".m4a", ".wav", ".ogg", ".oga", ".flac", ".aac", ".opus":
		if blk.Type == "audio" {
			return src
		}
	}
	return ""
}

func isLocalPDFURL(raw string) bool {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(parsed.Path), ".pdf")
}

func pdfFilename(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "Open PDF"
	}
	name := path.Base(parsed.Path)
	if name == "." || name == "/" || name == "" {
		return "Open PDF"
	}
	if decoded, err := url.PathUnescape(name); err == nil && decoded != "" {
		name = decoded
	}
	return name
}

var (
	emailAddress = regexp.MustCompile(`^[a-zA-Z0-9_+&.-]+@[\p{L}\p{M}0-9.-]+$`)
	phoneNumber  = regexp.MustCompile(`^\+?[(). 0-9-]*[0-9][(). 0-9-]*$`)
)

func validMailSubject(raw string) bool {
	if strings.ContainsAny(raw, "&#;") {
		return false
	}
	subject, err := url.PathUnescape(raw)
	return err == nil && !strings.Contains(subject, "%") && strings.IndexFunc(subject, unicode.IsControl) < 0
}

func safeRichTextLinkURL(raw string) string {
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return ""
	}
	scheme, value, _ := strings.Cut(strings.TrimSpace(raw), ":")
	switch strings.ToLower(scheme) {
	case "mailto":
		address, subject, hasSubject := strings.Cut(value, "?subject=")
		if !emailAddress.MatchString(address) {
			return ""
		}
		if hasSubject && !validMailSubject(subject) {
			return ""
		}
		return "mailto:" + value
	case "tel":
		if !phoneNumber.MatchString(value) {
			return ""
		}
		return "tel:" + value
	}
	return safeButtonURL(raw)
}

// safeAuthorURL returns an address that a page's author wrote. A path is
// relative to Notion, not to the site that shows the page, where it could name
// any same-origin address.
func safeAuthorURL(raw string) string {
	src := safeURL(raw)
	if !strings.HasPrefix(src, "/") {
		return src
	}
	if asset := notionasset.Source(src); asset != "" {
		return asset
	}
	return "https://www.notion.so" + src
}

func safeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Browsers treat backslashes as forward slashes and strip ASCII control
	// characters (including TAB/CR/LF) before parsing a URL. Either trick can
	// smuggle a protocol-relative or cross-origin authority past the checks
	// below — e.g. "/\\evil.com" or "/<TAB>/evil.com" normalize to
	// "//evil.com", and "https:\\evil.com" normalizes to "https://evil.com".
	// Reject both outright.
	if strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, isURLControlChar) >= 0 {
		return ""
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			// Reject opaque "scheme:opaque" forms with no authority; a browser
			// can still resolve these to a cross-origin host.
			return ""
		}
		return u.String()
	default:
		return ""
	}
}

func isURLControlChar(r rune) bool {
	return r < 0x20 || r == 0x7f
}

func (input RenderInput) publicLink(value string) string {
	if input.UnsafeRenderNotionSignedURLs {
		return safeAuthorURL(value)
	}
	return safeButtonURL(value)
}

func signedAsset(value string) bool {
	if !strings.Contains(value, "?") {
		return strings.Contains(value, "%") && notionasset.Signed(value)
	}
	return notionasset.Signed(value) || isNotionAssetURL(value) && strings.Contains(strings.ToLower(value), "x-amz-signature")
}
