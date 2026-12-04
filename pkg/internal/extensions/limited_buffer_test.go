package extensions

import (
	"bytes"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLimitedBufferWriteAndBounds(t *testing.T) {
	// Clamps capacity growth to Limit rather than doubling past it
	const limit = 1 << 20
	b := &LimitedBuffer{Limit: limit}
	chunk := bytes.Repeat([]byte("a"), 32<<10)
	for range 32 {
		n, err := b.Write(chunk)
		require.NoError(t, err)
		assert.Equal(t, len(chunk), n)
		assert.LessOrEqual(t, cap(b.Bytes()), limit)
	}
	assert.Len(t, b.Bytes(), limit)
	assert.False(t, b.Exceeded)

	// One more byte exceeds Limit and latches Exceeded
	n, err := b.Write([]byte("b"))
	assert.Zero(t, n)
	assert.ErrorIs(t, err, ErrResourceTooLarge)
	assert.True(t, b.Exceeded)

	// Subsequent empty write still fails once Exceeded is latched
	_, err = b.Write(nil)
	assert.ErrorIs(t, err, ErrResourceTooLarge)

	// Zero Limit accepts empty writes only; negative Limit rejects all writes
	zero := &LimitedBuffer{Limit: 0}
	_, err = zero.Write(nil)
	assert.NoError(t, err)
	_, err = zero.Write([]byte{1})
	assert.ErrorIs(t, err, ErrResourceTooLarge)

	neg := &LimitedBuffer{Limit: -1}
	_, err = neg.Write(nil)
	assert.ErrorIs(t, err, ErrResourceTooLarge)
	assert.True(t, neg.Exceeded)

	// MaxInt64 Limit works without integer overflow in doubling or bounds checks
	maxBuf := &LimitedBuffer{Limit: math.MaxInt64}
	_, err = maxBuf.Write([]byte("hello"))
	require.NoError(t, err)
	assert.Equal(t, []byte("hello"), maxBuf.Bytes())
}
