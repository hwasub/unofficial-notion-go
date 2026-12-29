// Package jsonsize estimates the memory that JSON text takes once it is decoded
// into maps and slices. The length of the text says little about it: 15 MiB of
// {"":0} decode to almost 800 MiB.
package jsonsize

import "math/bits"

// MaxDepth is the deepest nesting that Estimate follows.
const MaxDepth = 128

// Memory that a decoded JSON value takes besides its text, in bytes. A value
// sits in the 16 bytes of an interface in its array or object, a string or
// number has a header of 16 bytes of its own, an array one of 24 bytes, and an
// object is a map of 48 bytes with slots of 34 bytes in groups of eight. The
// figures are rounded up to what the allocator hands out, and the test compares
// the estimate with the heap of decoded samples.
const (
	decodedTextHeader  = 24
	decodedArrayHeader = 24
	decodedArrayItem   = 20 // append leaves a quarter more room than the items take
	decodedObject      = 48
	decodedObjectSlot  = 36
)

// Estimate returns about how much memory data takes once it is decoded into
// maps and slices, without decoding it. The result is at least len(data). ok
// is false when data nests deeper than MaxDepth.
//
// The scan only tells strings from structure and counts, so it accepts text
// that is not JSON. Decoding rejects that afterwards.
func Estimate(data []byte) (size int64, ok bool) {
	var (
		items    [MaxDepth + 1]int32 // values so far in each open array or object
		isObject [MaxDepth + 1]bool
		depth    int
		inToken  bool // within a number, true, false or null
	)
	value := func() {
		if items[depth] < 1<<30 {
			items[depth]++
		}
	}
	for i := 0; i < len(data); i++ {
		ch := data[i]
		switch ch {
		case '"':
			inToken = false
			size += decodedTextHeader
			if !isObject[depth] {
				value()
			}
			// Skip a run of text without dispatching each byte through
			// the structural scanner. An escape counts as one byte.
			start := i + 1
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' && i+1 < len(data) {
					i++
					size--
				}
			}
			size += int64(i - start)
		case '{', '[':
			inToken = false
			if !isObject[depth] {
				value()
			}
			if depth == MaxDepth {
				return 0, false
			}
			depth++
			items[depth] = 0
			isObject[depth] = ch == '{'
		case '}', ']':
			inToken = false
			n := int64(items[depth])
			if isObject[depth] {
				size += decodedObject
				if n > 0 {
					// Slots come in groups of eight that are at most seven eighths
					// full, and their number doubles as the object grows.
					slots := int64(8)
					if n > 8 {
						slots = int64(1) << bits.Len64(uint64(n*8/7))
					}
					size += slots * decodedObjectSlot
				}
			} else {
				size += decodedArrayHeader + n*decodedArrayItem
			}
			if depth > 0 {
				depth--
			}
		case ':':
			inToken = false
			// The value after the colon is counted as the member of the object.
			value()
		case ',', ' ', '\t', '\n', '\r':
			inToken = false
		default:
			if !inToken {
				inToken = true
				if ch == '-' || (ch >= '0' && ch <= '9') {
					size += decodedTextHeader
				}
				if !isObject[depth] {
					value()
				}
			}
			size++
		}
	}
	return max(size, int64(len(data))), true
}
