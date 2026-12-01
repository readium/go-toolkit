package audio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/readium/go-toolkit/pkg/fetcher"
)

// defaultCacheBlockSize is the granularity at which readCache fetches data when
// no size is configured. Reads are rounded up to whole blocks so that the many
// small, overlapping reads performed while probing an audio file coalesce into a
// few range requests.
const (
	defaultCacheBlockSize = 256 << 10
	maxProbeBytes         = 32 << 20 // per resource, including cache read-ahead
	maxProbeReads         = 64 << 10
	maxCacheBlocks        = 8192
)

var errProbeBudget = errors.New("audio metadata probe limit reached")

// readCache wraps a fetcher.Resource and serves reads from fixed-size blocks
// fetched on demand.
//
// Probing an audio file performs many small reads — tag headers, container
// boxes, duration markers, chapter samples — and the tag and duration passes
// both re-read the header region. On remote sources (HTTP, S3) and ZIP archives
// every read is a byte-range request, so without caching opening a multi-file
// audiobook fans out into hundreds of requests. Coalescing reads into block
// fetches (and reusing them across passes) cuts that to a handful per file.
//
// Reads may happen concurrently (chapter-title runs are fetched in parallel),
// so block map access is guarded by a mutex. Concurrent fetches of the same
// missing block may duplicate a request; that is harmless and rare, and beats
// holding the lock across remote I/O.
type readCache struct {
	fetcher.Resource
	size      int64
	blockSize int64
	retain    bool // Route chapter-sample reads through the cache too, see WithRetainedCache

	fetched    atomic.Int64
	reads      atomic.Int64
	blockCount atomic.Int64
	mu         sync.RWMutex
	blocks     map[int64][]byte
}

func newReadCache(res fetcher.Resource, size, blockSize int64, retain bool) *readCache {
	if blockSize <= 0 {
		blockSize = defaultCacheBlockSize
	}
	return &readCache{Resource: res, size: size, blockSize: blockSize, retain: retain, blocks: make(map[int64][]byte)}
}

// Length returns the known size without hitting the underlying resource.
func (c *readCache) Length(ctx context.Context) (int64, *fetcher.ResourceError) {
	if c.size >= 0 {
		return c.size, nil
	}
	return c.Resource.Length(ctx)
}

// Read serves the inclusive byte range [start, end] from cached blocks, fetching
// any missing blocks first.
func (c *readCache) Read(ctx context.Context, start, end int64) ([]byte, *fetcher.ResourceError) {
	if err := ctx.Err(); err != nil {
		return nil, fetcher.Other(err)
	}
	if c.reads.Add(1) > maxProbeReads {
		return nil, fetcher.Other(errProbeBudget)
	}
	if start < 0 || end < start {
		return nil, fetcher.RangeNotSatisfiable(errors.New("invalid probe range"))
	}
	if c.size < 0 {
		if start == 0 && end == 0 {
			return nil, fetcher.Other(errProbeBudget)
		}
		return c.readSource(ctx, start, end)
	}
	if start >= c.size {
		return []byte{}, nil
	}
	if start == 0 && end == 0 {
		end = c.size - 1
	}
	if end >= c.size {
		end = c.size - 1
	}

	if end-start+1 > maxProbeBytes {
		return nil, fetcher.Other(errProbeBudget)
	}
	firstBlock := start / c.blockSize
	lastBlock := end / c.blockSize
	if lastBlock-firstBlock+1 > maxCacheBlocks {
		return nil, fetcher.Other(errProbeBudget)
	}
	if err := c.fetch(ctx, firstBlock, lastBlock); err != nil {
		return nil, err
	}

	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]byte, 0, end-start+1)
	for b := firstBlock; b <= lastBlock; b++ {
		blk := c.blocks[b]
		base := b * c.blockSize
		lo := int64(0)
		if start > base {
			lo = start - base
		}
		hi := min(end-base+1, int64(len(blk)))
		if lo < hi {
			out = append(out, blk[lo:hi]...)
		}
	}
	return out, nil
}

// readSource charges both cache read-ahead and exact chapter reads against
// the same per-file I/O budget, including when a file has several text tracks.
func (c *readCache) readSource(ctx context.Context, start, end int64) ([]byte, *fetcher.ResourceError) {
	if err := ctx.Err(); err != nil {
		return nil, fetcher.Other(err)
	}
	if start < 0 || end < start || end-start >= maxProbeBytes {
		return nil, fetcher.Other(errProbeBudget)
	}
	// The fetcher convention reserves (0,0) for a whole-resource read.
	end = max(end, 1)
	n := end - start + 1
	for {
		used := c.fetched.Load()
		if n > maxProbeBytes-used {
			return nil, fetcher.Other(errProbeBudget)
		}
		if c.fetched.CompareAndSwap(used, used+n) {
			break
		}
	}
	return c.Resource.Read(ctx, start, end)
}

// cachedSlice returns the bytes for the inclusive range [start, end] if they are
// already fully present in the cache, without performing any read. The second
// return value reports whether it was a hit. The returned slice is a copy.
func (c *readCache) cachedSlice(start, end int64) ([]byte, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return (&retainedCache{size: c.size, blockSize: c.blockSize, blocks: c.blocks}).slice(start, end)
}

// snapshot returns the cache's blocks for retention on the publication after
// probing finishes. The block map is shared, not copied: no writes happen once
// probing is done, and retainedCache is read-only.
func (c *readCache) snapshot() *retainedCache {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.blocks) == 0 || c.size <= 0 {
		return nil
	}
	return &retainedCache{size: c.size, blockSize: c.blockSize, blocks: c.blocks}
}

// fetch ensures every block in [first, last] is cached, retrieving each run of
// contiguous missing blocks in a single underlying read.
func (c *readCache) fetch(ctx context.Context, first, last int64) *fetcher.ResourceError {
	for b := first; b <= last; {
		if c.hasBlock(b) {
			b++
			continue
		}
		runStart := b
		for b <= last {
			if c.hasBlock(b) {
				break
			}
			b++
		}
		runEnd := b - 1

		off := runStart * c.blockSize
		lastBase := runEnd * c.blockSize
		endOff := lastBase + min(c.blockSize-1, c.size-1-lastBase)
		n := endOff - off + 1
		if c.blockCount.Add(runEnd-runStart+1) > maxCacheBlocks {
			return fetcher.Other(errProbeBudget)
		}
		data, err := c.readSource(ctx, off, endOff)
		if err != nil {
			return err
		}
		if int64(len(data)) < n {
			return fetcher.Other(io.ErrUnexpectedEOF)
		}
		data = data[:n]
		if c.retain {
			data = bytes.Clone(data)
		}
		c.mu.Lock()
		for bi := runStart; bi <= runEnd; bi++ {
			lo := (bi - runStart) * c.blockSize
			hi := min(lo+c.blockSize, int64(len(data)))
			c.blocks[bi] = data[lo:hi]
		}
		c.mu.Unlock()
	}
	return nil
}

func (c *readCache) hasBlock(b int64) bool {
	c.mu.RLock()
	_, ok := c.blocks[b]
	c.mu.RUnlock()
	return ok
}
