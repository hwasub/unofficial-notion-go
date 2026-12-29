// Package notionasset classifies Notion asset URLs without performing network I/O.
package notionasset

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const MaxProxyDepth = 5

const Origin = "https://app.notion.com"

func IsHost(host string) bool {
	host = strings.ToLower(host)
	return host == "notion.so" || strings.HasSuffix(host, ".notion.so") || host == "notion.com" || strings.HasSuffix(host, ".notion.com")
}

func parsed(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	scheme, _, ok := strings.Cut(raw, ":")
	if !ok || (!strings.EqualFold(scheme, "https") && !strings.EqualFold(scheme, "http")) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil
	}
	// The checks of the path look at how it begins. A browser or a proxy
	// resolves "." and ".." first, and takes "\" for "/", so with them the path
	// that is requested would not be the path that was checked.
	if strings.Contains(u.Path, "\\") {
		return nil
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil
		}
	}
	return u
}

func legacy(u *url.URL) bool {
	switch strings.ToLower(u.Hostname()) {
	case "secure.notion-static.com", "prod-files-secure.s3.us-west-2.amazonaws.com", "prod-files-secure":
		return true
	case "s3.us-west-2.amazonaws.com", "s3-us-west-2.amazonaws.com":
		return strings.HasPrefix(u.Path, "/secure.notion-static.com/")
	}
	return false
}

func IsAsset(raw string) bool {
	if strings.HasPrefix(strings.TrimSpace(raw), "attachment:") {
		return true
	}
	return isAssetURL(parsed(raw))
}

func isAssetURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	publicBucket := (host == "s3.us-west-2.amazonaws.com" || host == "s3-us-west-2.amazonaws.com") && strings.HasPrefix(u.EscapedPath(), "/public.notion-static.com/")
	return publicBucket || isV012AssetURL(u)
}

func isV012AssetURL(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return legacy(u) || host == "file.notion.so" || host == "file.notion.com" || host == "img.notionusercontent.com" ||
		(IsHost(host) && (strings.HasPrefix(u.Path, "/image/") || strings.HasPrefix(u.Path, "/images/") || strings.HasPrefix(u.Path, "/icons/")))
}

// ProxySource returns the file behind a Notion image address.
func ProxySource(u *url.URL) string {
	if IsHost(u.Hostname()) && strings.HasPrefix(u.EscapedPath(), "/image/") {
		s, err := url.PathUnescape(strings.TrimPrefix(u.EscapedPath(), "/image/"))
		if err == nil {
			return s
		}
	}
	return ""
}

func Signed(raw string) bool { return signed(raw, 0, false) }

func signedInV012(raw string) bool { return signed(raw, 0, true) }

func signed(raw string, depth int, v012 bool) bool {
	u := parsed(raw)
	if v012 {
		if u == nil || !isV012AssetURL(u) {
			return false
		}
		for key := range u.Query() {
			if signatureKey(key) {
				return true
			}
		}
	} else if !isAssetURL(u) {
		return false
	} else if hasSignature(u) {
		return true
	}
	inner := ProxySource(u)
	return inner != "" && (depth >= MaxProxyDepth || signed(inner, depth+1, v012))
}

func hasSignature(u *url.URL) bool {
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		key, _, _ := strings.Cut(pair, "=")
		key, _ = url.QueryUnescape(key)
		if signatureKey(key) {
			return true
		}
	}
	return false
}

func signatureKey(key string) bool {
	k := strings.ToLower(key)
	return k == "signature" || k == "sig" || k == "tok" || k == "token" || k == "expirationtimestamp" || k == "exp" || k == "expires" || strings.HasPrefix(k, "x-amz-")
}

// Source recovers a stable asset identity. Opaque temporary URLs fail closed.
func Source(raw string) string { return source(strings.TrimSpace(raw), 0, false) }

func source(raw string, depth int, v012 bool) string {
	if depth > MaxProxyDepth || len(raw) > 32*1024 {
		return ""
	}
	if strings.HasPrefix(raw, "attachment:") {
		if strings.TrimPrefix(raw, "attachment:") != "" {
			return raw
		}
		return ""
	}
	if strings.HasPrefix(raw, "/images/") || strings.HasPrefix(raw, "/icons/") {
		return Origin + raw
	}
	u := parsed(raw)
	if !isAssetURL(u) || v012 && !isV012AssetURL(u) {
		return ""
	}
	if inner := ProxySource(u); inner != "" {
		return source(inner, depth+1, v012)
	}
	host := strings.ToLower(u.Hostname())
	if host == "file.notion.com" || host == "file.notion.so" {
		parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 5)
		if len(parts) == 5 && parts[0] == "f" && parts[1] == "f" && parts[2] != "" && parts[3] != "" && parts[4] != "" {
			return "attachment:" + parts[3] + ":" + parts[4]
		}
	}
	if host == "img.notionusercontent.com" {
		parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
		if len(parts) >= 3 && parts[0] == "s3" && parts[2] == "size" {
			decoded, err := url.PathUnescape(parts[1])
			file := strings.SplitN(decoded, "/", 4)
			if err == nil && len(file) == 4 && strings.HasPrefix(file[0], "prod-files-secure") && file[1] != "" && file[2] != "" && file[3] != "" {
				return "attachment:" + file[2] + ":" + file[3]
			}
		}
	}
	if legacy(u) {
		u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
	} else if signed(raw, 0, v012) {
		return ""
	}
	if legacyBuiltin(u) {
		u.Host = "app.notion.com"
	}
	u.Scheme = "https"
	return u.String()
}

// DownloadURL accepts only direct HTTPS Notion asset URLs, never attachment IDs.
func DownloadURL(raw string) string {
	u := parsed(raw)
	if !isAssetURL(u) || u.Scheme != "https" || !strings.Contains(u.Hostname(), ".") {
		// Notion's name for its bucket has no dot. Requesting it would ask the
		// caller's own network for a host of that name.
		return ""
	}
	if inner := ProxySource(u); inner != "" && Source(inner) == "" {
		return ""
	}
	if legacyBuiltin(u) && !Signed(raw) {
		u.Host = "app.notion.com"
	}
	return u.String()
}

func legacyBuiltin(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return (host == "www.notion.so" || host == "notion.so") && (strings.HasPrefix(u.Path, "/images/") || strings.HasPrefix(u.Path, "/icons/"))
}

// NeedsProxy reports whether a download needs a fresh proxy address tied to
// the current block. Legacy bucket URLs require a signature for direct use.
func NeedsProxy(raw string, now time.Time) bool {
	if raw == "" || strings.HasPrefix(raw, "attachment:") {
		return true
	}
	u := parsed(raw)
	if u == nil {
		return false
	}
	if ProxySource(u) != "" {
		return true
	}
	if hasSignature(u) && !expiration(u).After(now.Add(time.Minute)) {
		return true
	}
	return legacy(u) && u.Query().Get("X-Amz-Signature") == "" && u.Query().Get("Signature") == ""
}

// Expired reports whether a recognized expiry time has passed.
func Expired(raw string, now time.Time) bool {
	for depth := 0; depth <= MaxProxyDepth && raw != ""; depth++ {
		u := parsed(raw)
		if !isAssetURL(u) {
			return false
		}
		if expiry := expiration(u); !expiry.IsZero() && !expiry.After(now) {
			return true
		}
		raw = ProxySource(u)
	}
	return false
}

func expiration(u *url.URL) time.Time {
	var earliest time.Time
	set := func(t time.Time) {
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	q := u.Query()
	if q.Has("X-Amz-Expires") {
		start, dateErr := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
		seconds, ttlErr := strconv.ParseUint(q.Get("X-Amz-Expires"), 10, 32)
		if dateErr == nil && ttlErr == nil {
			set(start.Add(time.Duration(seconds) * time.Second))
		}
	}
	for _, key := range []string{"exp", "Expires", "expirationTimestamp"} {
		n, err := strconv.ParseInt(q.Get(key), 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		expiry := time.Unix(n, 0)
		if key == "expirationTimestamp" && n >= 1_000_000_000_000 {
			expiry = time.UnixMilli(n)
		}
		set(expiry)
	}
	if strings.EqualFold(u.Hostname(), "img.notionusercontent.com") {
		token := strings.Split(q.Get("tok"), ".")
		if len(token) == 3 {
			body, err := base64.RawURLEncoding.DecodeString(token[1])
			var claims struct {
				Expires int64 `json:"exp"`
			}
			if err == nil && json.Unmarshal(body, &claims) == nil && claims.Expires > 0 {
				set(time.Unix(claims.Expires, 0))
			}
		}
	}
	return earliest
}

func SigningSource(raw string) string {
	s := Source(raw)
	if strings.HasPrefix(s, "attachment:") {
		return s
	}
	u := parsed(s)
	if u != nil && legacy(u) {
		return s
	}
	return ""
}

// ForStorage keeps the file identities written by v0.2.12.
func ForStorage(raw string) string {
	if signedInV012(raw) {
		return source(strings.TrimSpace(raw), 0, true)
	}
	return raw
}

var diagnosticURL = regexp.MustCompile(`(?i)(https?://[^\s?#"<>]+)[?#][^\s"<>]*`)

// StripURLQueries removes HTTP queries and fragments from diagnostic messages.
func StripURLQueries(message string) string {
	return diagnosticURL.ReplaceAllString(message, "$1")
}
