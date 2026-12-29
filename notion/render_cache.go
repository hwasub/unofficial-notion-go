package notion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/flight"
)

// CacheStats is a point-in-time snapshot of render cache counters and size,
// suitable for exposing as metrics. It is returned by RenderCacheStats and
// DiskRenderCache.Snapshot.
type CacheStats struct {
	Entries    int   `json:"entries"`
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
	Hits       int64 `json:"hits"`
	Misses     int64 `json:"misses"`
	Evictions  int64 `json:"evictions"`
}

// renderCacheVersion is mixed into disk cache keys so renderer, sanitizer,
// template-contract, and local JS/CSS contract changes can invalidate cached
// Notion HTML without rewriting database rows.
const renderCacheVersion = "v12"

// Match the decoded function name, including JSON escapes and Unicode space.
func usesClock(raw []byte) bool {
	if !bytes.Contains(raw, []byte("now")) && !bytes.Contains(raw, []byte(`\u`)) {
		return false
	}
	d := jsontext.NewDecoder(bytes.NewReader(raw), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	name := false
	for {
		parent, n := d.StackIndex(d.StackDepth())
		token, err := d.ReadToken()
		if err != nil {
			return false
		}
		if name && token.Kind() == '"' && strings.TrimSpace(token.String()) == "now" {
			return true
		}
		name = parent == '{' && n%2 == 0 && token.Kind() == '"' && token.String() == "name"
	}
}

var (
	renderCacheMu sync.RWMutex
	renderCache   *DiskRenderCache
)

// DiskRenderCache stores rendered Notion HTML on ephemeral disk. It is a cache
// only; callers must be able to recreate values from durable database state.
//
// Deprecated: Use InitRenderCache and RenderPageCached for the shared cache.
type DiskRenderCache struct {
	dir      string
	maxBytes int64
	flight   flight.Group

	hits      atomic.Int64
	misses    atomic.Int64
	evictions atomic.Int64

	// pruneMu serializes directory scans. usedBytes estimates the cache size
	// between scans: puts add their size, and a scan replaces the estimate
	// with the measured total, so a put only scans the directory when the
	// estimate passes the budget, on the first put, or every
	// renderCacheRescanPuts puts to account for other writers.
	pruneMu       sync.Mutex
	scanned       bool
	usedBytes     int64
	putsSinceScan int
}

// renderCacheRescanPuts bounds how many puts may pass between directory scans,
// so files written by other processes sharing the directory are counted.
const renderCacheRescanPuts = 64

// InitRenderCache enables the Notion render cache in a directory of os.TempDir
// that only the current user can open. Passing a non-positive budget disables
// the cache, and so does a directory that belongs to someone else.
func InitRenderCache(maxBytes int64) {
	initRenderCache(maxBytes, filepath.Join(os.TempDir(), "unofficial-notion-go-"+strconv.Itoa(os.Getuid())))
}

func initRenderCache(maxBytes int64, dir string) {
	renderCacheMu.Lock()
	defer renderCacheMu.Unlock()
	dir = strings.TrimSpace(dir)
	if maxBytes <= 0 || makePrivateDir(dir) != nil {
		renderCache = nil
		return
	}
	renderCache = &DiskRenderCache{
		dir:      dir,
		maxBytes: maxBytes,
	}
}

// makePrivateDir creates dir for the current user alone. The directory for
// temporary files is shared, so another user may have made dir first, or a link
// in its place, to read cached pages or to plant HTML of their own.
func makePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if !isOwnDir(dir) {
		return fmt.Errorf("notion: %s is not a directory of the current user", dir)
	}
	return os.Chmod(dir, 0o700)
}

func isOwnDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && ownedByCurrentUser(info)
}

func currentRenderCache() *DiskRenderCache {
	renderCacheMu.RLock()
	defer renderCacheMu.RUnlock()
	return renderCache
}

// RenderCacheStats returns a stats snapshot (zero value when disabled).
func RenderCacheStats() CacheStats {
	c := currentRenderCache()
	if c == nil {
		return CacheStats{}
	}
	return c.Snapshot()
}

// RenderPageCached renders a Notion page, using the ephemeral disk cache when
// enabled. locale is part of the key because RenderInput.T output is baked into
// warning and UI strings.
//
// Renders with UnsafeRenderNotionSignedURLs bypass the cache entirely: their
// output embeds short-lived, sensitive Notion-hosted signed URLs that must not
// be written to ephemeral disk or served to a later request.
func RenderPageCached(input RenderInput, locale string) (string, error) {
	c := currentRenderCache()
	if c == nil || input.UnsafeRenderNotionSignedURLs {
		return RenderPage(input)
	}
	input.Now = input.formulaTime()
	key := RenderCacheKey(input, locale)
	return c.Do(key, func() (string, error) {
		return RenderPage(input)
	})
}

// RenderCacheKey returns the cache key for a RenderInput. A record map that
// uses now() includes the minute of RenderInput.Now, or the current minute
// when it is zero. Ingestion timestamps do not affect the key.
func RenderCacheKey(input RenderInput, locale string) string {
	h := sha256.New()
	writeHashPart(h, renderCacheVersion)
	writeHashPart(h, locale)
	writeHashPart(h, input.LocalizationVersion)
	writeHashPart(h, locationHashPart(input.Location))
	// Defensive: RenderPageCached already bypasses the cache for unsafe renders,
	// but mixing the flag in keeps the key honest if a caller ever routes an
	// unsafe render through Do directly.
	writeHashPart(h, strconv.FormatBool(input.UnsafeRenderNotionSignedURLs))
	writeHashPart(h, strconv.FormatBool(input.HideTemplateAndTranscriptChildren))
	writeHashPart(h, strconv.FormatBool(input.ShowRowProperties))
	writeHashPart(h, strconv.FormatBool(input.LinkChildDatabases))
	writeHashPart(h, input.PageID)
	writeHashPart(h, input.ResourceSlug)
	// Render limits are security policy, not just runtime tuning. Hash their
	// effective values so a render produced under a permissive policy cannot be
	// served to a later call with stricter bounds. Using effective values keeps
	// zero ("default") equivalent to spelling out the current default.
	writeHashPart(h, strconv.Itoa(resolveLimit(input.MaxRecordMapBytes, DefaultMaxRecordMapBytes)))
	writeHashPart(h, strconv.Itoa(resolveLimit(input.MaxBlocks, DefaultMaxBlocks)))
	writeHashPart(h, strconv.Itoa(resolveLimit(input.MaxOutputBytes, DefaultMaxOutputBytes)))
	if usesClock(input.RecordMap) {
		writeHashPart(h, input.formulaTime().UTC().Format(time.RFC3339))
	}
	writeHashBytes(h, input.RecordMap)
	writeHashMap(h, input.PagePaths)
	writeHashMap(h, input.PageURLs)
	writeHashMap(h, input.AssetURLs)
	writeHashPart(h, strconv.Itoa(len(input.AnchorBlockIDs)))
	for _, id := range input.AnchorBlockIDs {
		writeHashPart(h, id)
	}
	for _, warning := range input.Warnings {
		writeHashPart(h, warning.Kind)
		writeHashPart(h, strconv.Itoa(warning.Count))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Include the history of offsets. A fixed zone can share both the name
// and the present offset of a location that used to observe daylight saving.
func locationHashPart(location *time.Location) string {
	if location == nil {
		return ""
	}
	h := sha256.New()
	writeHashPart(h, location.String())
	for t := (time.Time{}).In(location); t.Year() <= 2100; {
		name, offset := t.Zone()
		_, end := t.ZoneBounds()
		writeHashPart(h, name)
		writeHashPart(h, strconv.Itoa(offset))
		writeHashPart(h, strconv.FormatInt(end.Unix(), 10))
		if end.IsZero() {
			break
		}
		if !end.After(t) {
			// Extrapolated POSIX rules can end a day early in leap years.
			end = t.Add(24 * time.Hour)
		}
		t = end
	}
	return string(h.Sum(nil))
}

// RenderSourceHash hashes the canonical source needed to render one Notion
// page. It is stored for diagnostics and future cache/debug tooling; full cache
// keys also include paths, assets, locale, and renderer version.
func RenderSourceHash(recordMap json.RawMessage) string {
	h := sha256.Sum256(recordMap)
	return hex.EncodeToString(h[:])
}

// MarshalRenderWarnings serializes warnings to a JSON array string suitable for
// storage. It returns "[]" when there are no warnings or on marshal failure.
func MarshalRenderWarnings(warnings []RenderWarning) string {
	if len(warnings) == 0 {
		return "[]"
	}
	data, err := json.Marshal(warnings)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// ParseRenderWarnings is the inverse of MarshalRenderWarnings. It parses a JSON
// array of warnings, dropping any entry with an empty Kind or non-positive
// Count, and returns nil for empty or invalid input.
func ParseRenderWarnings(raw string) []RenderWarning {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var warnings []RenderWarning
	if err := json.Unmarshal([]byte(raw), &warnings); err != nil {
		return nil
	}
	out := warnings[:0]
	for _, warning := range warnings {
		warning.Kind = strings.TrimSpace(warning.Kind)
		if warning.Kind == "" || warning.Count <= 0 {
			continue
		}
		out = append(out, warning)
	}
	return out
}

func writeHashMap(h interface{ Write([]byte) (int, error) }, values map[string]string) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	writeHashPart(h, strconv.Itoa(len(keys)))
	for _, key := range keys {
		writeHashPart(h, key)
		writeHashPart(h, values[key])
	}
}

func writeHashPart(h interface{ Write([]byte) (int, error) }, value string) {
	writeHashBytes(h, []byte(value))
}

// writeHashBytes writes a length-prefixed part without copying value, which
// for the record map can be tens of megabytes.
func writeHashBytes(h interface{ Write([]byte) (int, error) }, value []byte) {
	_, _ = h.Write([]byte(strconv.Itoa(len(value))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(value)
	_, _ = h.Write([]byte{0})
}

// Do returns the cached HTML for key, or calls load and stores its result.
// Concurrent loads of the same key are coalesced; load errors are returned and
// not cached, and values larger than the cache budget are not stored. When the
// cache is disabled it simply calls load.
func (c *DiskRenderCache) Do(key string, load func() (string, error)) (string, error) {
	if c == nil || c.maxBytes <= 0 || strings.TrimSpace(c.dir) == "" {
		return load()
	}
	if value, ok := c.get(key, true); ok {
		return value, nil
	}
	res, err := c.flight.Do(key, func() (any, error) {
		if value, ok := c.get(key, false); ok {
			return value, nil
		}
		value, err := load()
		if err != nil {
			return "", err
		}
		if int64(len(value)) <= c.maxBytes {
			_ = c.put(key, value)
		}
		return value, nil
	})
	if err != nil {
		return "", err
	}
	return res.(string), nil
}

// get reads a cached value. Only the first lookup of a Do call counts toward
// the hit and miss statistics, so a call is never counted as both.
func (c *DiskRenderCache) get(key string, count bool) (string, bool) {
	path := c.pathFor(key)
	var data []byte
	err := fs.ErrNotExist
	if isOwnDir(c.dir) {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		if count {
			c.misses.Add(1)
		}
		return "", false
	}
	// An entry that a crash or a full disk left incomplete, or that is not
	// what was written for this key, is no entry.
	sum, value, found := strings.Cut(string(data), "\n")
	if !found || sum != entrySum(key, value) {
		_ = os.Remove(path)
		if count {
			c.misses.Add(1)
		}
		return "", false
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	if count {
		c.hits.Add(1)
	}
	return value, true
}

// entrySum is the first line of a cache file: the checksum of its key and of
// the value on the lines after it.
func entrySum(key string, value string) string {
	h := sha256.New()
	_, _ = io.WriteString(h, key)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, value)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *DiskRenderCache) put(key string, value string) error {
	path := c.pathFor(key)
	if err := makePrivateDir(c.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	sum := entrySum(key, value)
	if _, err := tmp.WriteString(sum + "\n" + value); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	removeTmp = false
	c.maybePrune(int64(len(sum) + 1 + len(value)))
	return nil
}

// maybePrune records a put of size bytes and scans the directory only when the
// estimate says the cache may be over budget or a rescan is due.
func (c *DiskRenderCache) maybePrune(size int64) {
	c.pruneMu.Lock()
	defer c.pruneMu.Unlock()
	c.usedBytes += size
	c.putsSinceScan++
	if c.scanned && c.usedBytes <= c.maxBytes && c.putsSinceScan < renderCacheRescanPuts {
		return
	}
	c.usedBytes = c.prune()
	c.scanned = true
	c.putsSinceScan = 0
}

func (c *DiskRenderCache) pathFor(key string) string {
	if len(key) < 2 {
		key = RenderCacheKey(RenderInput{PageID: key}, "")
	}
	prefix := key[:2]
	return filepath.Join(c.dir, renderCacheVersion, prefix, key+".html")
}

type diskCacheFile struct {
	path    string
	size    int64
	modTime time.Time
}

// Snapshot returns current cache statistics by scanning the cache directory for
// entry count and total bytes alongside the live hit, miss, and eviction
// counters.
func (c *DiskRenderCache) Snapshot() CacheStats {
	files, used := c.files()
	return CacheStats{
		Entries:    len(files),
		UsedBytes:  used,
		LimitBytes: c.maxBytes,
		Hits:       c.hits.Load(),
		Misses:     c.misses.Load(),
		Evictions:  c.evictions.Load(),
	}
}

// prune evicts the least recently used entries until the cache fits its
// budget and returns the remaining size.
func (c *DiskRenderCache) prune() int64 {
	files, used := c.files()
	if used <= c.maxBytes {
		return used
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path < files[j].path
		}
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, file := range files {
		if used <= c.maxBytes {
			break
		}
		if err := os.Remove(file.path); err == nil {
			used -= file.size
			c.evictions.Add(1)
		}
	}
	return used
}

// staleTempFileAge is how long a temporary file may be in the cache directory.
// Writing an entry takes far less than a second.
const staleTempFileAge = 10 * time.Minute

func (c *DiskRenderCache) files() ([]diskCacheFile, int64) {
	base := c.dir
	var files []diskCacheFile
	var used int64
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if filepath.Dir(path) == base && path != base {
			digits, ok := strings.CutPrefix(d.Name(), "v")
			if !d.IsDir() {
				return nil
			}
			if !ok || digits == "" || strings.Trim(digits, "0123456789") != "" {
				return filepath.SkipDir
			}
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".tmp") {
			// A process that ended while it wrote an entry left this file. It
			// counts while it may still be written, and goes after that.
			if info, err := d.Info(); err == nil {
				if time.Since(info.ModTime()) > staleTempFileAge && os.Remove(path) == nil {
					return nil
				}
				used += info.Size()
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".html") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files = append(files, diskCacheFile{path: path, size: info.Size(), modTime: info.ModTime()})
		used += info.Size()
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, 0
	}
	return files, used
}
