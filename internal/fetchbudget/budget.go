// Package fetchbudget limits what assembling one page may request and receive.
// The size limit of a single response does not do that: a page can name any
// number of databases and views, and each of them costs a response.
package fetchbudget

import (
	"context"
	"sync/atomic"
)

const (
	maxRequests   = 1000
	responseSizes = 8        // responses of the maximum size
	minBytes      = 64 << 20 // for clients that set a small maximum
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

// Response counts the size of one response and reports whether it fits.
func (b *Budget) Response(size int) bool {
	return b == nil || b.bytes.Add(int64(size)) <= b.maxBytes
}

// Exhausted reports whether a request or a response was refused.
func (b *Budget) Exhausted() bool {
	return b != nil && (b.requests.Load() > maxRequests || b.bytes.Load() > b.maxBytes)
}
