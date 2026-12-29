package notionapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Local error codes for limits enforced by this client.
const (
	// ErrorCodeInvalidPageID marks an input without a valid Notion page ID.
	ErrorCodeInvalidPageID = "invalid_page_id"
	// ErrorCodeMaxResponseBytesExceeded marks a response over the size limit, or
	// a page over its request or data budget.
	ErrorCodeMaxResponseBytesExceeded = "max_response_bytes_exceeded"
	// ErrorCodeMaxBlocksExceeded marks a page block-count limit failure.
	ErrorCodeMaxBlocksExceeded = "max_blocks_exceeded"
	// ErrorCodeUnexpectedContentType marks a response whose Content-Type is not JSON.
	ErrorCodeUnexpectedContentType = "unexpected_content_type"
	// ErrorCodeMalformedResponse marks a response that is not valid JSON or
	// exceeds the structural limits Fetch enforces (nesting depth, array length).
	ErrorCodeMalformedResponse = "malformed_response"
	// ErrorCodeMissingBlocks marks a page response that remained incomplete
	// after the client requested every referenced block from Notion.
	ErrorCodeMissingBlocks = "missing_blocks"
	// ErrorCodePageNotFound marks a page that Notion does not know or did not
	// return, for example because it is not shared to the web.
	ErrorCodePageNotFound = "page_not_found"
)

// HTTPError reports a non-2xx response from the Notion API or a local response
// validation/completeness failure. Fetch and GetPage return it so callers can
// branch on the HTTP status, inspect a machine-readable code, and honor rate
// limits.
type HTTPError struct {
	StatusCode   int    // HTTP status code from upstream, or a synthetic status for local guards
	Code         string // optional machine-readable code for local client failures
	Message      string // parsed upstream error message, or a fallback
	RetryAfterMS int    // suggested retry delay in milliseconds, from Retry-After or clientData.retryAfter (0 if none)
}

// Error implements the error interface, formatting the status code and message.
// It is safe to call on a nil *HTTPError, which returns the empty string.
func (e *HTTPError) Error() string {
	if e == nil {
		return ""
	}
	message := strings.TrimSpace(e.Message)
	if message == "" {
		message = "request failed"
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("notion upstream %d: %s", e.StatusCode, message)
	}
	return message
}

// maxRetryAfterMS is the longest delay RetryAfterToMS returns: one day.
const maxRetryAfterMS = 24 * 60 * 60 * 1000

// RetryAfterToMS converts an HTTP Retry-After header value to milliseconds,
// relative to now. It accepts either a delay in seconds or an HTTP date, rounding
// fractional seconds up, and is at most one day. It returns 0 when value is empty, unparseable, or refers
// to a time already in the past.
func RetryAfterToMS(value string, now time.Time) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
		return int(min(seconds*1000+0.999999, maxRetryAfterMS))
	}
	if parsed, err := httpTimeParse(value); err == nil {
		delta := parsed.Sub(now)
		if delta < 0 {
			return 0
		}
		return int(min(delta/time.Millisecond, maxRetryAfterMS))
	}
	return 0
}

func httpTimeParse(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC1123, value); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC1123Z, value); err == nil {
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC850, value); err == nil {
		return parsed, nil
	}
	return time.Parse(time.ANSIC, value)
}

// IsTransportError reports a network failure or truncated response body,
// excluding cancellation and deadline errors.
func IsTransportError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}
