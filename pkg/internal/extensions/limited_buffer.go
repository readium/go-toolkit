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
	if b.Exceeded || b.Limit < int64(len(b.data)) || int64(len(p)) > b.Limit-int64(len(b.data)) {
		b.Exceeded = true
		return 0, ErrResourceTooLarge
	}
	need := len(b.data) + len(p)
	if need > cap(b.data) {
		newCap := min(max(int64(need), 2*int64(cap(b.data)), 512), b.Limit, int64(math.MaxInt))
		grown := make([]byte, len(b.data), int(newCap))
		copy(grown, b.data)
		b.data = grown
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *LimitedBuffer) Bytes() []byte { return b.data }
