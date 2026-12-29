package ingest

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// Built-in limits used when neither the environment nor the caller sets one.
const (
	defaultHardMaxAssets    = 500
	defaultHardMaxBlocks    = 10000
	defaultMaxAssets        = 200
	defaultMaxBlocks        = 5000
	defaultTimeoutMS        = 60000
	defaultMaxResponseBytes = 15728640
	hardMaxMissingBlocks    = 100
)

// StandardLimits returns the built-in fetch defaults without reading the environment.
func StandardLimits() DefaultLimits {
	return DefaultLimits{
		HardMaxAssets: defaultHardMaxAssets, HardMaxBlocks: defaultHardMaxBlocks,
		MaxAssets: defaultMaxAssets, MaxBlocks: defaultMaxBlocks,
		TimeoutMS: defaultTimeoutMS, MaxResponseBytes: defaultMaxResponseBytes,
	}
}

// DefaultLimitsFromEnv builds DefaultLimits from NOTION_INGESTOR_* environment
// variables, falling back to built-in defaults when a variable is unset or not
// a positive integer. Use DefaultLimitsFromEnvChecked to report bad settings.
func DefaultLimitsFromEnv() DefaultLimits {
	limits, _ := DefaultLimitsFromEnvChecked()
	return limits
}

// DefaultLimitsFromEnvChecked returns the same limits as DefaultLimitsFromEnv
// and an error naming any invalid settings, without including their values.
func DefaultLimitsFromEnvChecked() (DefaultLimits, error) {
	var invalid []error
	readInt := func(name string, fallback int) int {
		raw := os.Getenv(name)
		if raw == "" {
			return fallback
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			invalid = append(invalid, fmt.Errorf("%s must be a positive integer", name))
			return fallback
		}
		return parsed
	}
	limits := normalizeDefaultLimits(DefaultLimits{
		HardMaxAssets:    readInt("NOTION_INGESTOR_HARD_MAX_ASSETS", defaultHardMaxAssets),
		HardMaxBlocks:    readInt("NOTION_INGESTOR_HARD_MAX_BLOCKS", defaultHardMaxBlocks),
		MaxAssets:        readInt("NOTION_INGESTOR_MAX_ASSETS", defaultMaxAssets),
		MaxBlocks:        readInt("NOTION_INGESTOR_MAX_BLOCKS", defaultMaxBlocks),
		TimeoutMS:        readInt("NOTION_INGESTOR_TIMEOUT_MS", defaultTimeoutMS),
		MaxResponseBytes: readInt("NOTION_INGESTOR_MAX_RESPONSE_BYTES", defaultMaxResponseBytes),
	})
	return limits, errors.Join(invalid...)
}

// RequestLimitsFromMap resolves the effective RequestLimits from a raw request
// body map and the given defaults. Each override is parsed leniently and
// clamped to its allowed range; missing or invalid values fall back to the
// corresponding default.
//
// Deprecated: Use RequestLimitsForRequest with a typed FetchRequest.
func RequestLimitsFromMap(body map[string]any, defaults DefaultLimits) RequestLimits {
	defaults = normalizeDefaultLimits(defaults)
	return RequestLimits{
		MaxAssets:         clamp(body["max_assets"], defaults.MaxAssets, 0, defaults.HardMaxAssets),
		MaxBlocks:         clamp(body["max_blocks"], defaults.MaxBlocks, 1, defaults.HardMaxBlocks),
		MaxCollectionRows: clamp(body["max_collection_rows"], 0, 0, defaults.HardMaxBlocks),
		MaxMissingBlocks:  clamp(body["max_missing_blocks"], 0, 0, hardMaxMissingBlocks),
		TimeoutMS:         clamp(body["timeout_ms"], defaults.TimeoutMS, 1000, 300000),
		MaxResponseBytes:  defaults.MaxResponseBytes,
	}
}

// RequestLimitsForRequest resolves the effective RequestLimits for a
// FetchRequest, applying only the request's non-zero override fields on top of
// defaults.
func RequestLimitsForRequest(req FetchRequest, defaults DefaultLimits) RequestLimits {
	body := map[string]any{}
	if req.MaxAssets != 0 {
		body["max_assets"] = req.MaxAssets
	}
	if req.MaxBlocks != 0 {
		body["max_blocks"] = req.MaxBlocks
	}
	if req.MaxCollectionRows > 0 {
		body["max_collection_rows"] = req.MaxCollectionRows
	}
	if req.MaxMissingBlocks != 0 {
		body["max_missing_blocks"] = req.MaxMissingBlocks
	}
	if req.TimeoutMS != 0 {
		body["timeout_ms"] = req.TimeoutMS
	}
	return RequestLimitsFromMap(body, defaults)
}

// FetchRequestFromMap builds a FetchRequest from a raw request body map,
// parsing the page identifier, URL and optional numeric limits leniently.
//
// Deprecated: Decode JSON into FetchRequest directly.
func FetchRequestFromMap(body map[string]any) FetchRequest {
	return FetchRequest{
		PageID:            notionrecordmap.StringValue(body["page_id"]),
		URL:               notionrecordmap.StringValue(body["url"]),
		MaxAssets:         intValue(body["max_assets"]),
		MaxBlocks:         intValue(body["max_blocks"]),
		MaxCollectionRows: intValue(body["max_collection_rows"]),
		MaxMissingBlocks:  intValue(body["max_missing_blocks"]),
		TimeoutMS:         intValue(body["timeout_ms"]),
	}
}

func normalizeDefaultLimits(defaults DefaultLimits) DefaultLimits {
	if defaults == (DefaultLimits{}) {
		return StandardLimits()
	}
	defaults.HardMaxAssets = max(defaults.HardMaxAssets, 0)
	defaults.HardMaxBlocks = max(defaults.HardMaxBlocks, 1)
	defaults.MaxAssets = min(max(defaults.MaxAssets, 0), defaults.HardMaxAssets)
	defaults.MaxBlocks = min(max(defaults.MaxBlocks, 1), defaults.HardMaxBlocks)
	defaults.TimeoutMS = min(max(defaults.TimeoutMS, 1000), 300000)
	if defaults.MaxResponseBytes <= 0 {
		defaults.MaxResponseBytes = defaultMaxResponseBytes
	}
	return defaults
}

func normalizeRequestLimits(limits RequestLimits) RequestLimits {
	limits.MaxAssets = max(limits.MaxAssets, 0)
	limits.MaxMissingBlocks = min(max(limits.MaxMissingBlocks, 0), hardMaxMissingBlocks)
	if limits.MaxBlocks <= 0 {
		limits.MaxBlocks = defaultMaxBlocks
	}
	if limits.TimeoutMS <= 0 {
		limits.TimeoutMS = defaultTimeoutMS
	}
	limits.TimeoutMS = min(max(limits.TimeoutMS, 1000), 300000)
	if limits.MaxResponseBytes <= 0 {
		limits.MaxResponseBytes = defaultMaxResponseBytes
	}
	return limits
}

func clamp(value any, fallback int, min int, max int) int {
	parsed, ok := parseIntValue(value)
	if !ok {
		return fallback
	}
	if parsed < min {
		return min
	}
	if parsed > max {
		return max
	}
	return parsed
}

func intValue(value any) int {
	parsed, _ := parseIntValue(value)
	return parsed
}

func parseIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		if typed > math.MaxInt || typed < math.MinInt {
			return 0, false
		}
		return int(typed), true
	case float64:
		// float64(math.MaxInt) rounds up to exactly 2^63, hence >= on the
		// upper bound; math.MinInt (-2^63) converts exactly.
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed < math.MinInt || typed >= float64(math.MaxInt) {
			return 0, false
		}
		return int(typed), true
	case jsonNumber:
		parsed, err := strconv.Atoi(typed.String())
		return parsed, err == nil
	case string:
		parsed, err := strconv.Atoi(typed)
		return parsed, err == nil
	case nil:
		return 0, false
	default:
		parsed, err := strconv.Atoi(notionrecordmap.StringValue(value))
		return parsed, err == nil
	}
}

type jsonNumber interface {
	String() string
}

func (limits RequestLimits) collectionLimit() int {
	if limits.MaxCollectionRows <= 0 {
		return min(collectionReducerLimit, limits.MaxBlocks)
	}
	return min(limits.MaxCollectionRows, limits.MaxBlocks)
}
