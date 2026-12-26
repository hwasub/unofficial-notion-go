// Package fetchbudget limits what assembling one page may request and receive.
// The size limit of a single response does not do that: a page can name any
// number of databases and views, and each of them costs a response. Nor does
// the size of the responses as text: decoded, a response made of many small
// values takes fifty times its length. The budget therefore counts the memory
// that the decoded responses take.
package fetchbudget

import (
	"context"
	"sync/atomic"
)

const (
	maxRequests   = 1000
	responseSizes = 16        // times the maximum size of a response
	minBytes      = 128 << 20 // for clients that set a small maximum
)

// Budget counts the requests and response bytes of one page.
type Budget struct {
	requests atomic.Int64
	bytes    atomic.Int64
	maxBytes int64
}

type contextKey struct{}

// With returns a context that carries a budget, keeping the one ctx has.
func With(ctx context.Context, maxResponseBytes int64) context.Context {
	if From(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, &Budget{maxBytes: max(responseSizes*maxResponseBytes, minBytes)})
}

// From returns the budget of ctx, or nil, which has no limits.
func From(ctx context.Context) *Budget {
	budget, _ := ctx.Value(contextKey{}).(*Budget)
	return budget
}

// Request counts one request and reports whether it may be sent.
func (b *Budget) Request() bool {
	return b == nil || b.requests.Add(1) <= maxRequests && b.bytes.Load() <= b.maxBytes
}

// Response counts the size of one response, which is the memory it takes once
// decoded, and reports whether it fits.
func (b *Budget) Response(size int64) bool {
	return b == nil || b.bytes.Add(size) <= b.maxBytes
}

// Exhausted reports whether a request or a response was refused.
func (b *Budget) Exhausted() bool {
	return b != nil && (b.requests.Load() > maxRequests || b.bytes.Load() > b.maxBytes)
}
