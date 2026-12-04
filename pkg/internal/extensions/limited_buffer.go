package extensions

import (
	"errors"
	"math"
)

// MaxDocumentSize bounds the metadata documents read into memory by the toolkit.
const MaxDocumentSize = 32 << 20

// ErrResourceTooLarge is returned when a buffer's byte limit is exceeded.
var ErrResourceTooLarge = errors.New("resource too large to be read into memory")

// LimitedBuffer accumulates at most Limit bytes from a stream. Exceeded
// remains true even if a producer discards the write error.
type LimitedBuffer struct {
	Limit    int64
	data     []byte
	Exceeded bool
}

func (b *LimitedBuffer) Write(p []byte) (int, error) {
	if b.Exceeded || b.Limit < 0 {
		b.Exceeded = true
		return 0, ErrResourceTooLarge
	}
	limit := min(uint64(b.Limit), uint64(math.MaxInt))
	if uint64(len(b.data)) > limit || uint64(len(p)) > limit-uint64(len(b.data)) {
		b.Exceeded = true
		return 0, ErrResourceTooLarge
	}
	need := uint64(len(b.data)) + uint64(len(p))
	if need > uint64(cap(b.data)) {
		doubled := uint64(cap(b.data))
		if doubled <= limit/2 {
			doubled *= 2
		} else {
			doubled = limit
		}
		newCap := min(max(need, doubled, 512), limit)
		grown := make([]byte, len(b.data), int(newCap))
		copy(grown, b.data)
		b.data = grown
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *LimitedBuffer) Bytes() []byte { return b.data }
